package cl

import (
	"strings"
	"testing"

	llssa "github.com/xgo-dev/llgo/ssa"
	"github.com/xgo-dev/llvm"
)

func TestPromotedReceiverProjection(t *testing.T) {
	const src = `package promoted
type Base struct { n int }
func (b *Base) Value() int { if b == nil { return -1 }; return b.n }
type Middle struct { Base }
type Outer struct { Padding [16]*int; *Middle }
type Direct struct { Padding [16]*int; *Base }
type Nested struct { Direct }
var C interface{ Value() int } = Nested{}
var A interface{ Value() int } = Outer{}
var B interface{ Value() int } = Direct{}
`
	for _, tc := range []struct {
		name         string
		share, roots bool
	}{{"enabled", true, true}, {"disabled", false, true}, {"no-roots", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			ssapkg, _, files := buildGoSSAPkg(t, src)
			prog := newLLSSAProgForTarget(t, &llssa.Target{GOOS: "js", GOARCH: "wasm", WasmProfile: "j32", LLVMTarget: "wasm32-unknown-emscripten"})
			defer prog.Dispose()
			prog.EnableGCRoots(tc.roots)
			prog.EnableCooperativeSafepoints(true)
			pkg, _, err := NewPackageExWithEmbedMetaOptions(prog, nil, nil, nil, ssapkg, files, nil, false, Options{SharePromotedMethods: tc.share})
			if err != nil {
				t.Fatal(err)
			}
			mod := pkg.Module()
			if err := llvm.VerifyModule(mod, llvm.ReturnStatusAction); err != nil {
				t.Fatal(err)
			}
			for _, typ := range []string{"Outer", "Direct", "Nested"} {
				name := "promoted." + typ + ".Value"
				body := llvmFunction(t, mod.String(), name)
				if strings.Contains(body, "alloca %promoted."+typ) == tc.share {
					t.Errorf("%s unexpected receiver spill:\n%s", name, body)
				}
				if strings.Contains(body, "AssertNilDeref") != (typ == "Outer") {
					t.Errorf("%s changed embedded pointer nil checks:\n%s", name, body)
				}
				if tc.share && tc.roots {
					g := mod.NamedGlobal(name + "$gcmap")
					if g.IsNil() || g.Initializer().Operand(0).ZExtValue() != 1 {
						t.Errorf("%s must root just the forwarded pointer:\n%s", name, body)
					}
				}
			}
		})
	}
}
