package interp

import (
	"archive/zip"
	"bytes"
	"go/types"
	"strings"
	"testing"
)

func TestCheckPackage(t *testing.T) {
	c := NewContext()
	dep, err := c.CheckPackage("example.org/host/v2", map[string][]byte{
		"host.go": []byte(`package host
type Box[T any] struct { Value T }
func (b Box[T]) Get() T { return b.Value }
type Counter = Box[int]
func New[T any](v T) Box[T] { return Box[T]{v} }
`),
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Imports = Imports{dep.Types.Path(): dep.Types}
	p, err := c.CheckPackage("main", map[string][]byte{
		"z.go": []byte(`package main
import "unsafe"
var _ [8]byte = [unsafe.Sizeof(int(0))]byte{}
var _ [8]byte = [unsafe.Sizeof((*byte)(nil))]byte{}
var _ [24]byte = [unsafe.Sizeof([]int{})]byte{}
var _ [16]byte = [unsafe.Sizeof(struct{ X int64; Y byte }{})]byte{}
func main() { var _ int = counter.Get() }
`),
		"a.go": []byte(`// The first file.
package main
import h "example.org/host/v2"
var counter h.Counter = h.New(42)
`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Syntax) != 2 || p.Fset.Position(p.Syntax[0].Pos()).Filename != "a.go" || p.Syntax[0].Doc == nil {
		t.Fatal("missing sorted syntax or comments")
	}
	if !p.Types.Complete() || len(p.Types.Imports()) != 2 || len(c.Imports) != 1 {
		t.Fatal("unexpected package graph")
	}
	info := p.TypesInfo
	if len(info.Instances) != 1 || len(info.Selections) != 1 || len(info.InitOrder) == 0 || len(info.Scopes) == 0 || len(info.FileVersions) != 2 {
		t.Fatalf("type info: %d instances, %d selections, %d initializers, %d scopes, %d versions", len(info.Instances), len(info.Selections), len(info.InitOrder), len(info.Scopes), len(info.FileVersions))
	}
	for expr, sel := range info.Selections {
		if sel.Kind() != types.MethodVal || sel.Obj().Name() != "Get" || sel.Obj().Pkg() != dep.Types || info.Uses[expr.Sel] != sel.Obj() || info.TypeOf(expr) == nil {
			t.Fatalf("method identity lost: %v", sel)
		}
	}
	for id, inst := range info.Instances {
		if id.Name != "New" || inst.TypeArgs.At(0) != types.Typ[types.Int] {
			t.Fatalf("unexpected instantiation: %v", inst)
		}
	}
	if s, err := p.BuildSSA(); err != nil || s.Func("main") == nil {
		t.Fatal("could not build SSA with generic imports")
	}
	if pkg, err := c.Imports.Import("unsafe"); err != nil || pkg != types.Unsafe {
		t.Fatalf("unsafe: %v %v", pkg, err)
	}
}

func TestBuildSSA(t *testing.T) {
	c := NewContext()
	dep, err := c.CheckPackage("example.org/host", map[string][]byte{
		"host.go": []byte(`package host
func Frame(cb func(int32)) { panic("should not execute") }`),
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Imports = Imports{dep.Types.Path(): dep.Types}
	p, err := c.CheckPackage("main", map[string][]byte{
		"main.go": []byte(`package main
import "example.org/host"

func Step(seed int32) int32 {
    for j:=int32(0); j<10; j++ { seed = seed*31 + j }
    host.Frame(func(v int32){ seed += v })
    return seed
}
func main() { Step(42) }`),
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := p.BuildSSA()
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Pkg != p.Types || pkg.Prog.Fset != p.Fset || pkg.Func("main") == nil {
		t.Fatal("SSA lost source package information")
	}
	step := pkg.Func("Step")
	if step == nil || len(step.Blocks) < 3 || len(step.AnonFuncs) != 1 || len(step.AnonFuncs[0].FreeVars) != 1 {
		t.Fatal("missing loop or callback")
	}
	host := pkg.Prog.Package(dep.Types)
	if host == nil || host.Func("Frame") == nil || host.Func("Frame").Blocks != nil {
		t.Fatal("missing external host declaration")
	}
}

func TestBuildSSAFailure(t *testing.T) {
	p, err := NewContext().CheckPackage("main", map[string][]byte{"broken.go": []byte("package main; func main(){}")})
	if err != nil {
		t.Fatal(err)
	}
	p.TypesInfo.Defs = nil // Simulate a malformed external frontend snapshot.
	if pkg, err := p.BuildSSA(); pkg != nil || err == nil || !strings.Contains(err.Error(), "broken.go:1:") {
		t.Fatalf("malformed SSA input: %v, %v", pkg, err)
	}
}

func TestCheckPackageErrors(t *testing.T) {
	c := NewContext()
	c.Imports = Imports{"old": types.NewPackage("old", "old")}
	tests := []struct{ path, name, src, want string }{
		{"", "x.go", "package x", "invalid package path"},
		{"unsafe", "x.go", "package x", "invalid package path"},
		{"old", "x.go", `package old; import _ "old"`, "already exists"},
		{"x", "x.txt", "package x", "Go filename"},
		{"x", "bad.go", "package x\nfunc (", "bad.go:2:"},
		{"x", "missing.go", `package x; import _ "missing"`, "could not import missing"},
		{"x", "incomplete.go", `package x; import _ "old"`, "could not import old"},
		{"x", "type.go", "package x\n//line input.go:17:1\nvar s string = 1", "input.go:17:"},
	}
	for _, tt := range tests {
		if p, err := c.CheckPackage(tt.path, map[string][]byte{tt.name: []byte(tt.src)}); err == nil || p != nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: got %v, want %s", tt.name, err, tt.want)
		}
	}
	if _, err := c.CheckPackage("x", nil); err == nil {
		t.Fatal("accepted empty input")
	}
	if _, err := c.CheckPackage("x", map[string][]byte{"a.go": []byte("package x"), "b.go": []byte("package y")}); err == nil {
		t.Fatal("accepted mixed packages")
	}
	if _, err := c.CheckPackage("x", map[string][]byte{"x.go": []byte("package x")}); err != nil {
		t.Fatal(err)
	}
}

func TestReadImportsErrors(t *testing.T) {
	if _, err := ReadImports([]byte("invalid")); err == nil {
		t.Fatal("accepted invalid ZIP")
	}
	for _, name := range []string{"", "a.gox", "unsafe.gox", "../invalid.gox", "a.go"} {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		if name != "" {
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte("bad export data")); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if imp, err := ReadImports(buf.Bytes()); err == nil || imp != nil {
			t.Errorf("accepted invalid import %q", name)
		}
	}
}

func TestCompileLLI(t *testing.T) {
	c := NewContext()
	c.Target = TargetLLI
	ir, err := c.CompileLLI(map[string][]byte{
		"main.go": []byte("package main; func main(){add(2,3)}"),
		"add.go":  []byte("package main; func add(x,y int)int{return x+y}"),
	})
	if err != nil || !bytes.Contains(ir, []byte("main.add")) {
		t.Fatalf("missing function: %v", err)
	}
	if _, err := c.CompileIR("bad.go", []byte("package main; func main(){ missing() }")); err == nil || !strings.Contains(err.Error(), "bad.go:") {
		t.Fatalf("missing location: %v", err)
	}
}
