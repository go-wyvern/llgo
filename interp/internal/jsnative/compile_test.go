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

const api = "github.com/xgo-dev/llgo/interp/testdata/lli/api"

func nativeImports(t *testing.T) interp.Imports {
	t.Helper()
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
	return imports
}

func TestLower(t *testing.T) {
	imports := nativeImports(t)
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
type Nested struct{ Large }
func (l Large) Local() int { return int(l.marker[0]) }
var expression = Large.Add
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
	promoted = new(Nested)
	println(expression(Large{Counter: counter}, 1))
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
	// Only a private, indirect receiver can use the pointer entry in a
	// Wasm method table. Even Wrapper contains a widened {ptr, i32} slot on J32.
	checkEntry := func(mod llvm.Module, typ, method string, shared bool) {
		t.Helper()
		g := mod.NamedGlobal("_llgo_main." + typ)
		if g.IsNil() || g.IsDeclaration() {
			t.Fatalf("missing descriptor for %s", typ)
		}
		// Method.Ifn_ and Tfn_ are widened J32 pointers {ptr, i32}.
		methods := g.Initializer().Operand(2)
		for i := 0; i < methods.OperandsCount(); i++ {
			entry := methods.Operand(i)
			ifn, tfn := entry.Operand(2).Operand(0), entry.Operand(3).Operand(0)
			if !strings.HasSuffix(ifn.Name(), ")."+method) {
				continue
			}
			value := mod.NamedFunction("main." + typ + "." + method)
			if value.IsNil() || !strings.Contains(value.String(), "byval(%main."+typ+")") {
				t.Fatalf("%s.%s: missing indirect value receiver", typ, method)
			}
			if (shared && tfn != ifn) || (!shared && tfn != value) {
				t.Errorf("%s.%s: ifn=%s tfn=%s, want shared=%v", typ, method, ifn.Name(), tfn.Name(), shared)
			}
			return
		}
		t.Fatalf("missing %s.%s", typ, method)
	}
	for _, typ := range []string{"Wrapper", "Small", "Large", "Nested"} {
		checkEntry(m, typ, "Add", true)
	}
	checkEntry(m, "Large", "Local", false)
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
	checkEntry(traced.Module(), "Large", "Add", false)
	if traced.FuncOf("main.(*Sibling).Add").Name() == traced.FuncOf("main.(*Wrapper).Add").Name() {
		t.Fatal("caller-tracking build shared promoted wrappers")
	}
	if strings.Contains(ir, "llgo_invoke") {
		t.Error("unexpected interpreter bridge")
	}
}

func TestLowerFunctions(t *testing.T) {
	imports := nativeImports(t)
	rt := imports[llssa.PkgRuntime]
	ctx := &interp.Context{Imports: imports}
	checked, err := ctx.CheckPackage("main", map[string][]byte{
		"main.go": []byte(`package main
type T struct{}
type Other struct{ T }
var seed int
func (T) Update(n int) int { return helper(n) + seed }
func helper(n int) int { return n * 2 }
func nested() func() func(int) int {
	return func() func(int) int { return func(n int) int { return helper(n) } }
}
func box(n int) any { return n }
func boxed() any { return box(5) }
func sink(*int) {}
func catch() {}
func (T) Call() {}
func demo() int { x := 4; sink(&x); defer catch(); return x }
func main() { println(demo()); Other{}.Call() }
`),
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := checked.BuildSSA()
	if err != nil {
		t.Fatal(err)
	}
	globals := map[string]bool{"__llgo_module_nocallers": true}
	for _, names := range []map[string]bool{nil, {"main.missing": true}} {
		if _, err := jsnative.LowerFunctions(pkg, checked.Syntax, rt, globals, nil, names); err == nil {
			t.Fatalf("accepted invalid selection %v", names)
		}
	}
	names := map[string]bool{"main.T.Update": true, "main.nested": true, "main.demo": true, "main.boxed": true}
	update, err := jsnative.LowerFunctions(pkg, checked.Syntax, rt, globals, nil, names)
	if err != nil {
		t.Fatal(err)
	}
	defer update.Prog.Dispose()
	m := update.Module()
	if err := llvm.VerifyModule(m, llvm.ReturnStatusAction); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"main.T.Update", "main.nested", "main.nested$1", "main.nested$1$1"} {
		if f := m.NamedFunction(name); f.IsNil() || f.IsDeclaration() {
			t.Errorf("missing selected function or nested closure %s", name)
		}
	}
	if f := m.NamedFunction("main.boxed"); f.IsNil() || !strings.Contains(f.String(), "@main.box(") {
		t.Error("editable boxing call was folded into its caller")
	}
	if !strings.Contains(m.NamedFunction("main.T.Update").String(), "CooperativeSafepoint") {
		t.Error("update depends on current callee cost")
	}
	if f := m.NamedFunction("main.helper"); f.IsNil() || !f.IsDeclaration() {
		t.Error("unchanged callee must be external")
	}
	if g := m.NamedGlobal("main.seed"); g.IsNil() || !g.IsDeclaration() {
		t.Error("package state must be external")
	}
	if f := m.NamedFunction("main.demo"); f.IsNil() || !strings.Contains(f.String(), "runtime.StartRecoverFrame") {
		t.Error("updated caller assumed unchanged callee cannot recover")
	}
	for _, name := range []string{"main.init", "main.main", "main.Other.Update", "main.Other.Call"} {
		if !m.NamedFunction(name).IsNil() {
			t.Errorf("unexpected symbol %s in update", name)
		}
	}

	// Future versions of sink may retain x. Future versions of catch or
	// Call may use recover, even through a promoted method wrapper.
	names = map[string]bool{"main.sink": true, "main.catch": true, "main.T.Call": true, "main.helper": true, "main.box": true}
	base, err := jsnative.LowerEditable(pkg, checked.Syntax, rt, globals, nil, names)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Prog.Dispose()
	m = base.Module()
	if err := llvm.VerifyModule(m, llvm.ReturnStatusAction); err != nil {
		t.Fatal(err)
	}
	if f := m.NamedFunction("main.boxed"); f.IsNil() || !strings.Contains(f.String(), "@main.box(") {
		t.Error("editable boxing call was folded into its caller")
	}
	if !strings.Contains(m.NamedFunction("main.T.Update").String(), "CooperativeSafepoint") {
		t.Error("caller depends on current callee cost")
	}
	demo := m.NamedFunction("main.demo").String()
	if !strings.Contains(demo, "runtime.Alloc") || !strings.Contains(demo, "runtime.StartRecoverFrame") {
		t.Error("caller assumed current escape or recover behavior")
	}
	if !strings.Contains(m.NamedFunction("main.(*Other).Call").String(), "StartRecoverFrameAlias") {
		t.Error("promoted wrapper lost recover alias")
	}
}
