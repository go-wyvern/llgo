//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp

import (
	"bytes"
	"go/token"
	"go/types"
	"math"
	"strings"
	"testing"

	"github.com/xgo-dev/llvm"
)

func TestEditTemplate(t *testing.T) {
	// A real imported function and a method with the same name must
	// remain distinct even if all of their numeric arguments change.
	host := types.NewPackage("test/host", "host")
	arg := types.NewVar(token.NoPos, host, "arg", types.Typ[types.Float64])
	sig := types.NewSignatureType(nil, nil, nil, types.NewTuple(arg), types.NewTuple(arg), false)
	host.Scope().Insert(types.NewFunc(token.NoPos, host, "Scale", sig))
	host.MarkComplete()
	c := &Context{Imports: Imports{"test/host": host}}
	plan := func(src string) *editPlan {
		t.Helper()
		x, err := c.CheckPackage("main", map[string][]byte{"main.go": []byte(src)})
		if err != nil {
			t.Fatal(err)
		}
		return planEdits([]byte(src), x)
	}
	const source = `package main
import "test/host"
type S struct{}
func (S) Scale(a float64) float64 {return a}
func main() {
 // nested call
//line edit.xgo:99:1
 n:=123; _=n; _=host.Scale
 f:=S{}.Scale(host.Scale(1.25)); _=f
}`
	x := plan(source)
	y := plan(strings.NewReplacer("123", "7", "1.25", "42.0").Replace(source))
	if x == nil || y == nil || !bytes.Equal(x.template, y.template) || y.values[0][0] != 7 || y.values[1][0] != math.Float64bits(42) {
		t.Fatalf("unexpected plans %+v, %+v", x, y)
	}
	if _, err := c.CheckPackage("main", map[string][]byte{"main.go": x.template}); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(x.template, plan(strings.Replace(source, "host.Scale(1.25)", "S{}.Scale(1.25)", 1)).template) {
		t.Fatal("ignored changed callee")
	}
	// Use Go's target-checked rounding, including subnormals and an int
	// too large to represent exactly as float64. Do not key by digits only.
	edge := plan("package main;func main(){x:=9223372036854775807; y:=5e-324; y=9007199254740993; _,_=x,y}")
	if edge == nil || edge.values[0][0] != math.MaxInt64 || edge.values[1][0] != 1 || edge.values[1][1] != math.Float64bits(1<<53) {
		t.Fatalf("lost numeric type or precision: %+v", edge)
	}
	integer := plan("package main;func main(){x:=1;_=x}")
	floating := plan("package main;func main(){x:=1.0;_=x}")
	if bytes.Equal(integer.template, floating.template) {
		t.Fatal("literal type lost")
	}
	for _, stmt := range []string{
		"const n = 42", "var a [42]int; _ = a", "_ = 42 + 2", "var __llgo_edit_i int; __llgo_edit_i=42;_ = __llgo_edit_i",
		"func(a ...int){}(42, 3)", "func(a any){}(42)",
	} {
		if p := plan("package main; func main(){" + stmt + "}"); p != nil {
			t.Errorf("unexpected edit in %s", stmt)
		}
	}
}

func TestEditArchive(t *testing.T) {
	var cache editArchive
	m := Imports{"host": types.NewPackage("host", "host")}
	cache.remember(m, []byte("bundle-a"))
	key := cache.key(m)
	if key == "" {
		t.Fatal("lost host snapshot")
	}
	m["host"] = types.NewPackage("host", "host")
	if cache.key(m) != "" {
		t.Fatal("replaced package accepted")
	}
	cache.remember(m, []byte("bundle-b"))
	if cache.key(m) == key {
		t.Fatal("archive change ignored")
	}
	m["extra"] = types.NewPackage("extra", "extra")
	if cache.key(m) != "" {
		t.Fatal("extra package accepted")
	}
}

func TestEditMaterialization(t *testing.T) {
	ctx := llvm.NewContext()
	defer ctx.Dispose()
	m := ctx.NewModule("main")
	defer m.Dispose()
	i, f := ctx.Int64Type(), ctx.DoubleType()
	plan := editPlan{values: [2][]uint64{{0, math.MaxInt64}, {math.Float64bits(1.25)}}}
	for k, typ := range []llvm.Type{i, f} {
		array := llvm.ArrayType(typ, len(plan.values[k])+1)
		global := llvm.AddGlobal(m, array, "main."+editNames[k])
		global.SetInitializer(llvm.ConstNull(array))
	}
	if err := plan.materialize(m); err != nil {
		t.Fatal(err)
	}
	for k, expected := range []llvm.Value{
		llvm.ConstArray(i, []llvm.Value{llvm.ConstInt(i, 0, false), llvm.ConstInt(i, math.MaxInt64, false), llvm.ConstInt(i, 2, false)}),
		llvm.ConstArray(f, []llvm.Value{llvm.ConstFloat(f, 1.25), llvm.ConstFloat(f, 1)}),
	} {
		g := m.NamedGlobal(editSymbols[k])
		if g.IsNil() || g.Initializer() != expected || g.Visibility() != llvm.HiddenVisibility || g.Linkage() != llvm.ExternalLinkage {
			t.Fatalf("unexpected edit table %d in %s", k, m.String())
		}
	}
	if err := plan.materialize(m); err == nil {
		t.Fatal("materialized a second time without fresh globals")
	}
}
