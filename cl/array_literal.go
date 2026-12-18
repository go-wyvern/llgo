package cl

import (
	"go/constant"
	"go/types"

	llssa "github.com/xgo-dev/llgo/ssa"
	"golang.org/x/tools/go/ssa"
)

// compileArrayLiteral lowers the initialization immediately following a fresh
// allocation. Keep the normal allocation, escape decision and GC roots. Neither
// slices nor variadic arguments may expose the immutable initializer itself.
func (p *context) compileArrayLiteral(b llssa.Builder, alloc *ssa.Alloc, tail []ssa.Instruction) int {
	array, ok := alloc.Type().(*types.Pointer).Elem().Underlying().(*types.Array)
	if !ok || array.Len() < 32 || !staticInitBoundedArraySizeAllowed(array) ||
		p.inCFunc || p.options.Debug || p.options.DebugSymbols || p.isRecoverSlotAddr(alloc) {
		return 0
	}
	dst := p.bvals[alloc]
	if dst.IsNil() { // C varargs and elided allocations have no Go storage.
		return 0
	}
	boxed := isAny(array.Elem())
	if elem, ok := array.Elem().Underlying().(*types.Basic); !boxed && (!ok || elem.Info()&types.IsInteger == 0) {
		return 0
	}
	consts, consumed := arrayLiteralConstants(alloc, tail, int(array.Len()), boxed)
	if consumed == 0 {
		return 0
	}
	var indices []byte
	if boxed {
		consts, indices = indexedIntegerConstants(consts)
		if indices == nil {
			return 0
		}
	}
	elem := p.type_(array.Elem(), llssa.GoDecl)
	values := make([]llssa.Expr, len(consts))
	for i, c := range consts {
		value := p.compileValue(b, c)
		if boxed {
			value = b.MakeInterface(elem, value)
		}
		values[i] = value
	}
	if !b.InitConstArray(dst, values, indices) {
		return 0
	}
	return consumed
}

// Every address and optional conversion must be used only by its own
// store. Reject holes, dynamic indices and any intervening operation.
// go/ssa delays stores for array literals but emits them immediately for
// slice literals and variadic calls.
func arrayLiteralConstants(alloc *ssa.Alloc, tail []ssa.Instruction, n int, boxed bool) ([]*ssa.Const, int) {
	stride := 2
	if boxed {
		stride++
	}
	if len(tail) < stride*n {
		return nil, 0
	}
	if first, ok := tail[0].(*ssa.IndexAddr); !ok || first.X != alloc {
		return nil, 0
	}
	_, interleaved := tail[stride-1].(*ssa.Store)
	values := make([]*ssa.Const, n)
	for i := range values {
		start, end := i*stride, (i+1)*stride-1
		if !interleaved {
			start, end = i*(stride-1), n*(stride-1)+i
		}
		addr, ok := tail[start].(*ssa.IndexAddr)
		if !ok || addr.X != alloc {
			return nil, 0
		}
		if index, ok := staticInitConstIndex(addr.Index); !ok || index != i {
			return nil, 0
		}
		store, ok := tail[end].(*ssa.Store)
		if !ok || store.Addr != addr || singleNonDebugReferrer(addr) != store {
			return nil, 0
		}
		src := store.Val
		if boxed {
			box, ok := tail[start+1].(*ssa.MakeInterface)
			if !ok || src != box || singleNonDebugReferrer(box) != store {
				return nil, 0
			}
			src = box.X
		}
		c, ok := src.(*ssa.Const)
		if !ok || c.Value == nil || c.Value.Kind() != constant.Int {
			return nil, 0
		}
		values[i] = c
	}
	return values, n * stride
}

// A static []any would still require two pointer relocations per element.
// Intern each (dynamic type, integer) once, including distinct named types.
// Only use byte indices when they replace at least half the boxed entries.
func indexedIntegerConstants(values []*ssa.Const) ([]*ssa.Const, []byte) {
	type key struct {
		typ  types.Type
		bits uint64
	}
	seen := make(map[key]byte)
	var unique []*ssa.Const
	indices := make([]byte, len(values))
	for i, c := range values {
		n, ok := constant.Uint64Val(c.Value)
		if !ok {
			s, exact := constant.Int64Val(c.Value)
			if !exact {
				return nil, nil
			}
			n = uint64(s)
		}
		k := key{c.Type(), n}
		index, found := seen[k]
		if !found {
			if len(unique) >= 256 || len(unique) >= len(values)/2 {
				return nil, nil
			}
			index = byte(len(unique))
			seen[k] = index
			unique = append(unique, c)
		}
		indices[i] = index
	}
	return unique, indices
}
