package cl

import (
	"go/constant"
	"go/types"
	"strings"
	"testing"

	llssa "github.com/xgo-dev/llgo/ssa"
	"golang.org/x/tools/go/ssa"
)

func TestArrayLiteralInit(t *testing.T) {
	small := strings.Repeat("1,12,", 16)
	src := `package literal
type Tag int
func all(v ...any) []any { return v }
func boxed() []any { return all(` + strings.Repeat("1,12,", 3000) + `) }
func tags() []any { return []any{` + strings.Repeat("1,Tag(1),int64(-1),uint64(18446744073709551615),", 8) + `} }
func scalar() []uint32 { return []uint32{` + small + `} }
func delayed() *[32]int { return &[32]int{` + small + `} }
func dynamic(x int) []any { return all(` + small + `x) }
func sparse() *[33]int { return &[33]int{` + small + `} }
func sideEffect(f func() int) []any { return []any{` + small + `f()} }
func loop(n int) []any {
	var s []any
	for i:=0; i<n; i++ { s = all(` + small + `); s[1]=i }
	return s
}
`
	for _, target := range []llssa.Target{
		{GOOS: "js", GOARCH: "wasm", LLVMTarget: "wasm32-unknown-emscripten", WasmProfile: "j32"},
		{GOOS: "linux", GOARCH: "amd64"},
	} {
		t.Run(target.GOARCH, func(t *testing.T) {
			roots := target.GOARCH == "wasm"
			ir := compileInterfaceBoxIR(t, src, ssa.InstantiateGenerics, &target, roots)
			body := llvmFunction(t, ir, "literal.boxed")
			if !strings.Contains(ir, "constant [6000 x i8]") || !strings.Contains(body, "zext i8") ||
				strings.Count(body, "getelementptr") > 20 || strings.Count(body, "  store ") > 20 {
				t.Error("large variadic literal should use a small table and one indexed loop")
			}
			if !strings.Contains(body, "runtime.AllocZ") || roots && !strings.Contains(body, "llvm_gc_root_chain") {
				t.Error("lost scanned backing storage or explicit GC roots")
			}
			if !strings.Contains(ir, "constant [4 x %") {
				t.Error("different dynamic types with identical bits should retain distinct entries")
			}
			for _, name := range []string{"boxed", "tags", "loop", "scalar", "delayed"} {
				body := llvmFunction(t, ir, "literal."+name)
				if !strings.Contains(body, "@_llgo_arraylit") {
					t.Errorf("%s missing private initializer", name)
				}
				if (name == "scalar" || name == "delayed") && !strings.Contains(body, "llvm.memmove") {
					t.Errorf("%s missing copy to fresh array", name)
				}
			}
			for _, name := range []string{"dynamic", "sparse", "sideEffect"} {
				if strings.Contains(llvmFunction(t, ir, "literal."+name), "@_llgo_arraylit") {
					t.Errorf("%s should use ordinary stores", name)
				}
			}
		})
	}
}

func TestIndexedIntegerConstants(t *testing.T) {
	values := make([]*ssa.Const, 514)
	for i := range values {
		values[i] = ssa.NewConst(constant.MakeInt64(int64(i%256)), types.Typ[types.Int])
	}
	unique, indices := indexedIntegerConstants(values)
	if len(unique) != 256 || len(indices) != len(values) || indices[255] != 255 || indices[256] != 0 {
		t.Fatal("must preserve all 256 unsigned byte indices")
	}
	values[513] = ssa.NewConst(constant.MakeInt64(-1), types.Typ[types.Int])
	if _, indices := indexedIntegerConstants(values); indices != nil {
		t.Fatal("257 distinct constants would truncate byte indices")
	}
	if _, indices := indexedIntegerConstants(values[:32]); indices != nil {
		t.Fatal("do not build a table for unique values")
	}
}
