package cl

import (
	"go/types"
	"slices"
	"testing"

	"golang.org/x/tools/go/ssa"
)

func TestHostNonRecoverMethods(t *testing.T) {
	dep, root := buildCallerFrameSSAProgram(t, "example.org/host", `package host
type T struct{}
func (*T) Plain() {}
func (*T) Recovers() { recover() }
func (T) External()
type Alias = T
type Generic[T any] struct{}
func (Generic[T]) Method() {}
`, "main", `package main
import "example.org/host"
type Promoted struct{ host.T }
func main(){
 var p Promoted
 defer p.Plain()
 defer p.Recovers()
}
`)
	ct := NewCallerTracking()
	names := ct.NonRecoverMethods(dep)
	if !slices.Equal(names, []string{"example.org/host.(*T).Plain"}) {
		t.Fatalf("unexpected facts %q", names)
	}
	// Build the same host package from declarations, as in the browser.
	prog := ssa.NewProgram(dep.Prog.Fset, ssa.InstantiateGenerics)
	prog.CreatePackage(dep.Pkg, nil, nil, true)
	ctx := &context{goPkg: root}
	named := dep.Pkg.Scope().Lookup("T").Type().(*types.Named)
	for i := 0; i < named.NumMethods(); i++ {
		method := named.Method(i)
		fn := prog.FuncValue(method)
		if fn == nil || !ctx.callMayRecover(fn) {
			t.Fatalf("missing facts for %s must be conservative", method)
		}
		ctx.options.HostNonRecoverMethods = map[string]bool{names[0]: true}
		if ctx.callMayRecover(fn) != (method.Name() != "Plain") {
			t.Fatalf("incorrect recover contract for %s", method)
		}
		ctx.options.HostNonRecoverMethods = nil
	}
}
