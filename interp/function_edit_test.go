//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp

import (
	"maps"
	"strings"
	"testing"
)

func TestFunctionPlan(t *testing.T) {
	const src = `package main
type T struct { i int }
type U struct { i int }
func (t *T) next(n int) int { return n + 1 }
func (u *U) next(n int) int { return n + 1 }
func helper(n int) int {
//line script.x:53:1
	f := func(x int) int { return x * 3 }
	return f(n)
}
func main() { t:=new(T); println(t.next(helper(4))) }
`
	var c Context
	parse := func(input string) (*functionPlan, *CheckedPackage) {
		t.Helper()
		p := &Package{filename: "main.go", source: []byte(input)}
		checked, err := c.CheckPackage("main", map[string][]byte{p.filename: p.source})
		if err != nil {
			t.Fatal(err)
		}
		return planFunctions(p, checked, "archive"), checked
	}
	base, _ := parse(src)
	if base == nil || len(base.names) != 4 {
		t.Fatalf("unexpected snapshot %+v", base)
	}
	for _, tc := range []struct {
		from, to string
		names    []string
	}{
		{"script.x:53", "script.x:77", nil},
		{"return n + 1", "if n > 0 {return n - 1}; return n", []string{"main.(*T).next"}},
		{"x * 3", "x - 1", []string{"main.helper"}},
		{"helper(4)", "helper(8)", []string{"main.main"}},
	} {
		plan, checked := parse(strings.Replace(src, tc.from, tc.to, 1))
		set, update := plan.selectBodies(base.key)
		if !update || len(set) != len(tc.names) {
			t.Fatalf("%v: selected %v, update=%v", tc, set, update)
		}
		for _, name := range tc.names {
			if !set[name] {
				t.Fatalf("expected %q in %v", name, set)
			}
		}
		plan.restrict(set)
		ssa, err := checked.BuildSSA()
		if err != nil {
			t.Fatal(err)
		}
		for _, fn := range []string{"helper", "main"} {
			if (len(ssa.Func(fn).Blocks) > 0) != set["main."+fn] {
				t.Fatalf("%s: unexpected body", fn)
			}
		}
	}
	both, _ := parse(strings.ReplaceAll(src, "return n + 1", "return n * 2"))
	got, ok := both.selectBodies(base.key)
	if !ok || !maps.Equal(got, map[string]bool{"main.(*T).next": true, "main.(*U).next": true}) {
		t.Fatal(got)
	}
	for _, s := range []string{
		strings.Replace(src, "i int", "i int; f string", 1),
		strings.Replace(src, "helper(n int)", "helper(n int, args ...int)", 1),
		src + "func other(){}\n",
		src + "const Max = 10\n",
	} {
		plan, _ := parse(s)
		if _, ok := plan.selectBodies(base.key); ok {
			t.Errorf("reused changed declarations: %s", s)
		}
	}
	for _, k := range []string{"", base.key[:4], "other" + base.key[5:]} {
		if _, ok := base.selectBodies(k); ok {
			t.Fatal("accepted another compiler archive")
		}
	}
	if plan, _ := parse(strings.Replace(src, "func helper", "//go:noinline\nfunc helper", 1)); plan != nil {
		t.Fatal("ignored pragma")
	}
	if plan, _ := parse(src + "func F[T any](v T) T {return v}\n"); plan != nil {
		t.Fatal("accepted generics")
	}
	const globals = `package main
func f() int { return 1 }
var x = f()
var y = g()
func read() int { return y }
func g() int { return 42 }
func main() { println(x) }
`
	before, _ := parse(globals)
	same, _ := parse(strings.Replace(globals, "return 1", "return 1234", 1))
	if set, ok := same.selectBodies(before.key); !ok || len(set) != 1 || !set["main.f"] {
		t.Fatal("moving declarations invalidated unchanged initializer order")
	}
	after, _ := parse(strings.Replace(globals, "return 1", "return read()", 1))
	if _, ok := after.selectBodies(before.key); ok {
		t.Fatal("reused main.init despite a new transitive dependency")
	}
}
