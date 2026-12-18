//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package jsnative_test

import (
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xgo-dev/llgo/interp"
	"github.com/xgo-dev/llgo/interp/internal/jsnative"
	llssa "github.com/xgo-dev/llgo/ssa"
	"github.com/xgo-dev/llvm"
)

func TestLower(t *testing.T) {
	const api = "github.com/xgo-dev/llgo/interp/testdata/lli/api"
	path := filepath.Join(t.TempDir(), "native.zip")
	cmd := exec.Command("go", "run", "../../../chore/wasmimports", "-native", "-o", path, api, "sync/atomic")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("wasmimports: %v\n%s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	imports, err := interp.ReadImports(data)
	if err != nil {
		t.Fatal(err)
	}
	ctx := &interp.Context{Imports: imports}
	checked, err := ctx.CheckPackage("main", map[string][]byte{
		"main.go": []byte(`package main
import "` + api + `"
import "sync/atomic"
type Wrapper struct{ *api.Counter }
type Sibling struct{ *api.Counter; marker int }
type Embedded struct{ api.Counter }
type Small struct{ marker byte; *api.Counter }
type Large struct{ marker [32]byte; *api.Counter }
type Addable interface{ Add(int) int }
var byInterface Addable
var box, promoted any
func main() {
	counter := api.New(40)
	println(counter.Add(2))
	promoted = &Wrapper{counter}
	byInterface = &Sibling{counter, 1}
	println(byInterface.Add(1))
	promoted = new(Embedded)
	promoted = new(Small)
	promoted = new(Large)
	box = new(atomic.Pointer[api.Counter])
}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := checked.BuildSSA()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jsnative.Lower(pkg, checked.Syntax, nil, nil, nil); err == nil {
		t.Fatal("missing runtime metadata accepted")
	}
	p, err := jsnative.Lower(pkg, checked.Syntax, imports[llssa.PkgRuntime], map[string]bool{"__llgo_module_nocallers": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Prog.Dispose()
	m := p.Module()
	if err := llvm.VerifyModule(m, llvm.ReturnStatusAction); err != nil {
		t.Fatal(err)
	}
	// Sibling and Wrapper share the same first field. Keep separate entries
	// for a by-value embedding, and for identical fields at different offsets.
	sibling, wrapper := p.FuncOf("main.(*Sibling).Add"), p.FuncOf("main.(*Wrapper).Add")
	if sibling == nil || wrapper == nil || sibling.Name() != wrapper.Name() || !wrapper.HasBody() {
		t.Fatal("identical promoted pointer wrappers were not shared")
	}
	for name, fn := range map[string]llssa.Function{"Sibling": sibling, "Wrapper": wrapper} {
		recv := fn.RawType().(*types.Signature).Params().At(0).Type()
		if !types.Identical(recv, types.NewPointer(pkg.Type(name).Type())) {
			t.Fatalf("%s lost its own Go receiver type: %s", name, recv)
		}
	}
	for _, name := range []string{"main.(*Embedded).Add", "main.(*Small).Add", "main.(*Large).Add", "main.Sibling.Add", "main.Wrapper.Add"} {
		if fn := m.NamedFunction(name); fn.IsNil() || fn.IsDeclaration() {
			t.Fatalf("missing independent method body %s", name)
		}
	}
	ir := m.String()
	for _, part := range []string{"wasm32-unknown-emscripten", "main.init", "main.main", api + ".New", api + ".(*Counter).Add", "+exception-handling"} {
		if !strings.Contains(ir, part) {
			t.Errorf("missing %q in native IR", part)
		}
	}
	if !strings.Contains(ir, "StartRecoverFrameAlias") {
		t.Fatal("missing host facts must preserve promoted method aliases")
	}
	fast, err := jsnative.Lower(pkg, checked.Syntax, imports[llssa.PkgRuntime], map[string]bool{"__llgo_module_nocallers": true}, map[string]bool{api + ".(*Counter).Add": true})
	if err != nil {
		t.Fatal(err)
	}
	defer fast.Prog.Dispose()
	if strings.Contains(fast.Module().String(), "StartRecoverFrameAlias") {
		t.Fatal("redundant recover alias for promoted method")
	}
	traced, err := jsnative.Lower(pkg, checked.Syntax, imports[llssa.PkgRuntime], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Prog.Dispose()
	if traced.FuncOf("main.(*Sibling).Add").Name() == traced.FuncOf("main.(*Wrapper).Add").Name() {
		t.Fatal("caller-tracking build shared promoted wrappers")
	}
	if strings.Contains(ir, "llgo_invoke") {
		t.Error("unexpected interpreter bridge")
	}
}
