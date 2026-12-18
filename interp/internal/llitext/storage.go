package llitext

import (
	"fmt"
	"go/constant"
	"go/types"
	"strconv"

	"golang.org/x/tools/go/ssa"
)

// Script structs use consecutive i64 slots. Embedded script fields are inline.
// Imported structs occupy one slot containing an opaque host object handle.
func pointerElem(t types.Type) types.Type { return t.Underlying().(*types.Pointer).Elem() }
func (c *compiler) localStruct(t types.Type) *types.Struct {
	if n, ok := types.Unalias(t).(*types.Named); ok && n.Obj().Pkg() != c.pkg.Pkg {
		return nil
	}
	s, _ := t.Underlying().(*types.Struct)
	return s
}
func (c *compiler) words(t types.Type) int {
	if s := c.localStruct(t); s != nil {
		n := c.offset(s, s.NumFields())
		return max(n, 1)
	}
	if a, ok := t.Underlying().(*types.Array); ok {
		if a.Len() == 0 || a.Len() > 1<<20 || c.words(a.Elem()) != 1 {
			c.fail("array storage %s", a)
		}
		return int(a.Len())
	}
	c.check(t)
	return 1
}
func (c *compiler) offset(s *types.Struct, i int) int {
	var words int
	for j := 0; j < i; j++ {
		words += c.words(s.Field(j).Type())
		if words > 1<<20 {
			c.fail("oversized struct")
		}
	}
	return words
}
func (c *compiler) storage(n int) string {
	if n == 1 {
		return c.global("global i64 0")
	}
	return c.global(fmt.Sprintf("global [%d x i64] zeroinitializer", n))
}
func (c *compiler) hostOp(name string, args ...string) string {
	a := [4]string{"0", "0", "0", "0"}
	copy(a[:], args)
	return c.temp("call i64 @llgo_invoke(ptr %s, i64 0, i64 %s, i64 %s, i64 %s, i64 %s)", c.literal(name), a[0], a[1], a[2], a[3])
}
func (c *compiler) embedded(t types.Type) *types.Named {
	s := c.localStruct(t)
	if s == nil || s.NumFields() == 0 || !s.Field(0).Embedded() {
		return nil
	}
	n, ok := types.Unalias(s.Field(0).Type()).(*types.Named)
	if !ok || n.Obj().Pkg() == nil || n.Obj().Pkg() == c.pkg.Pkg {
		return nil
	}
	if _, ok := n.Underlying().(*types.Struct); !ok {
		return nil
	}
	return n
}
func (c *compiler) alloc(x *ssa.Alloc) {
	t := pointerElem(x.Type())
	n := c.words(t)
	count := strconv.Itoa(n)
	if c.embedded(t) != nil || x.Heap && (c.fn != c.pkg.Func("main") || x.Block().Index != 0 || x.Comment == "varargs") {
		c.line("%%%s = add i64 %s, 0", x.Name(), c.hostOp("llgo.alloc", count))
	} else {
		var addr string
		if x.Heap {
			addr = c.storage(n)
		} else {
			if n > 512 {
				c.fail("large local allocation %s", t)
			}
			addr = c.temp("alloca i64, i32 %d", n)
			for i := range n {
				c.line("store i64 0, ptr %s", c.at(addr, i))
			}
		}
		c.line("%%%s = ptrtoint ptr %s to i64", x.Name(), addr)
	}
	if b := c.embedded(t); b != nil {
		name, ok := types.Unalias(t).(*types.Named)
		if !ok {
			c.fail("anonymous imported embedding")
		}
		class := name.Obj().Name()
		cls := c.temp("call i64 @llgo_string(ptr %s, i64 %d)", c.literal(class), len(class))
		h := c.hostOp("llgo.new."+b.Obj().Pkg().Path()+"."+b.Obj().Name(), c.value(x), cls, count)
		c.line("store i64 %s, ptr %s", h, c.address(x))
	}
}

func (c *compiler) at(p string, i int) string {
	if i == 0 {
		return p
	}
	return c.temp("getelementptr i64, ptr %s, i32 %d", p, i)
}

func (c *compiler) copySlots(dst, src string, n int) {
	if n > 512 {
		c.fail("large value copy")
	}
	for i := range n {
		value := c.temp("load i64, ptr %s", c.at(src, i))
		c.line("store i64 %s, ptr %s", value, c.at(dst, i))
	}
}
func (c *compiler) snapshot(x ssa.Value, src string) {
	n := c.words(x.Type())
	dst := c.temp("alloca i64, i32 %d", n)
	c.copySlots(dst, src, n)
	c.line("%%%s = ptrtoint ptr %s to i64", x.Name(), dst)
}
func (c *compiler) store(x *ssa.Store) {
	dst := c.address(x.Addr)
	if c.localStruct(x.Val.Type()) != nil {
		src := c.temp("inttoptr i64 %s to ptr", c.value(x.Val))
		c.copySlots(dst, src, c.words(x.Val.Type()))
		return
	}
	word := c.value(x.Val)
	c.line("store i64 %s, ptr %s", word, dst)
	if field, ok := x.Addr.(*ssa.FieldAddr); ok && c.embedded(pointerElem(field.X.Type())) != nil && field.Field > 0 {
		switch t := types.Unalias(x.Val.Type()).(type) {
		case *types.Basic:
			if t.Kind() != types.String {
				return
			}
		case *types.Named:
			if _, ok := t.Underlying().(*types.Struct); !ok {
				return
			}
		default:
			return
		}
		c.hostOp("llgo.set", c.value(field.X), strconv.Itoa(c.offset(c.localStruct(pointerElem(field.X.Type())), field.Field)), word)
	}
}
func (c *compiler) fieldAddr(x *ssa.FieldAddr) {
	t := pointerElem(x.X.Type())
	if s := c.localStruct(t); s != nil {
		if c.embedded(t) != nil && directField(s.Field(x.Field).Type()) {
			slot := c.temp("add i64 %s, %d", c.value(x.X), 8*c.offset(s, x.Field))
			p := c.temp("inttoptr i64 %s to ptr", slot)
			c.line("%%%s = load i64, ptr %s", x.Name(), p)
			return
		}
		c.line("%%%s = add i64 %s, %d", x.Name(), c.value(x.X), 8*c.offset(s, x.Field))
		return
	}
	// Go SSA spells promoted host method calls as field addresses through
	// the embedding. The host can resolve them directly on the outer type.
	s := t.Underlying().(*types.Struct)
	if !s.Field(x.Field).Embedded() {
		c.fail("access to host field %s", s.Field(x.Field))
	}
	for _, use := range *x.Referrers() {
		call, ok := use.(*ssa.Call)
		if !ok || len(call.Call.Args) == 0 || call.Call.Args[0] != x || call.Call.StaticCallee() == nil || call.Call.StaticCallee().Signature.Recv() == nil {
			c.fail("host field used as data %s", s.Field(x.Field))
		}
	}
	c.line("%%%s = add i64 %s, 0", x.Name(), c.value(x.X))
}
func (c *compiler) field(x *ssa.Field) {
	s := c.localStruct(x.X.Type())
	if s == nil {
		c.fail("read of host field %s", x.X.Type())
	}
	raw := c.temp("inttoptr i64 %s to ptr", c.value(x.X))
	addr := c.at(raw, c.offset(s, x.Field))
	if c.localStruct(x.Type()) != nil {
		c.snapshot(x, addr)
		return
	}
	c.line("%%%s = load i64, ptr %s", x.Name(), addr)
}

func (c *compiler) indexAddr(x *ssa.IndexAddr) {
	t, ok := x.X.Type().Underlying().(*types.Pointer)
	if !ok {
		c.fail("non-array indexing")
	}
	a, ok := t.Elem().Underlying().(*types.Array)
	if !ok {
		c.fail("non-array indexing")
	}
	index, ok := x.Index.(*ssa.Const)
	if !ok {
		c.fail("dynamic index")
	}
	n, ok := constant.Int64Val(index.Value)
	if !ok || n < 0 || n >= a.Len() {
		c.fail("array index")
	}
	c.line("%%%s = add i64 %s, %d", x.Name(), c.value(x.X), n*8)
}
func (c *compiler) pack(x *ssa.Slice) {
	a, ok := x.X.(*ssa.Alloc)
	if !ok || a.Comment != "varargs" || x.Low != nil || x.High != nil || x.Max != nil {
		c.fail("non-variadic slice")
	}
	handle := c.hostOp("llgo.slice", c.value(a), strconv.Itoa(c.words(pointerElem(a.Type()))))
	c.line("%%%s = add i64 %s, 0", x.Name(), handle)
}
func (c *compiler) box(x *ssa.MakeInterface) {
	refs := *x.Referrers()
	if len(refs) == 1 {
		if _, ok := refs[0].(*ssa.Panic); ok {
			return
		}
	}
	t := types.Unalias(x.X.Type())
	v := c.value(x.X)
	if b, ok := t.(*types.Basic); ok {
		c.check(b)
		if b.Kind() != types.String {
			v = c.hostOp("llgo.box."+b.Name(), v)
		}
	} else if p, ok := t.(*types.Pointer); ok && c.localStruct(p.Elem()) != nil {
		n, ok := types.Unalias(p.Elem()).(*types.Named)
		if !ok || c.embedded(n) == nil {
			c.fail("script interface conversion of %s", t)
		}
		slot := c.temp("inttoptr i64 %s to ptr", v)
		h := c.temp("load i64, ptr %s", slot)
		v = c.hostOp("llgo.interface."+n.Obj().Name(), v, h)
	} else if _, ok := t.Underlying().(*types.Struct); !ok || c.localStruct(t) != nil {
		c.fail("interface conversion of %s", t)
	}
	c.line("%%%s = add i64 %s, 0", x.Name(), v)
}

// Expose a closure-compatible entry for each parameterless script method.
func (c *compiler) thunk(f *ssa.Function) {
	sig := f.Signature
	if sig.Recv() == nil || sig.Params().Len() != 0 || sig.Results().Len() != 0 {
		return
	}
	ptr, ok := sig.Recv().Type().(*types.Pointer)
	if !ok {
		return
	}
	n, ok := ptr.Elem().(*types.Named)
	if !ok {
		return
	}
	name := "main." + n.Obj().Name() + "." + f.Name()
	fmt.Fprintf(&c.code, "\ndefine i64 @%s(i64 %%this,i64,i64,i64,i64,i64) {\n", quote(name))
	c.line("call i64 @%s(i64 %%this)", quote(c.names[f]))
	c.line("ret i64 0")
	c.code.WriteString("}\n")
}
