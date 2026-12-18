package ssa

import (
	"go/types"

	"github.com/xgo-dev/llvm"
)

// InitConstArray initializes a fresh array using a private, read-only table.
// A non-nil indices slice supplies one index into values per destination
// element. This keeps repeated interface literals small even in PIC modules.
// It returns false if any entry requires a runtime value.
func (b Builder) InitConstArray(dst Expr, values []Expr, indices []byte) bool {
	for _, value := range values {
		if !llvmConstant(value) {
			return false
		}
	}
	prog := b.Prog
	array := prog.Elem(dst.Type)
	n := int(array.RawType().Underlying().(*types.Array).Len())
	if indices == nil {
		if len(values) != n {
			panic("InitConstArray: mismatched array length")
		}
		src := b.arrayLiteralData(prog.ConstArray(array, values))
		b.memmove(dst, src, b.physicalPointerIndex(SizeOf(prog, array)), prog.BoolVal(false))
		return true
	}
	if len(indices) != n {
		panic("InitConstArray: mismatched index count")
	}
	for _, i := range indices {
		if int(i) >= len(values) {
			panic("InitConstArray: index out of range")
		}
	}
	elem := prog.Index(array)
	tableType := prog.Type(types.NewArray(elem.RawType(), int64(len(values))), GoDecl)
	indexType := prog.Type(types.NewArray(types.Typ[types.Byte], int64(n)), GoDecl)
	table := b.arrayLiteralData(prog.ConstArray(tableType, values))
	ids := b.arrayLiteralData(prog.ConstByteArray(indexType, indices))
	b.Times(prog.IntVal(uint64(n), prog.Int()), func(i Expr) {
		id := b.Load(b.mapLitIndexAddr(ids, i))
		value := b.Load(b.mapLitIndexAddr(table, b.Convert(prog.Int(), id)))
		b.Store(b.mapLitIndexAddr(dst, i), value)
	})
	return true
}

func (b Builder) arrayLiteralData(init Expr) Expr {
	g := llvm.AddGlobal(b.Pkg.mod, init.impl.Type(), "_llgo_arraylit")
	g.SetInitializer(init.impl)
	g.SetAlignment(int(b.Prog.AlignOf(init.Type)))
	g.SetLinkage(llvm.PrivateLinkage)
	g.SetGlobalConstant(true)
	g.SetUnnamedAddr(true)
	return Expr{g, b.Prog.Pointer(init.Type)}
}
