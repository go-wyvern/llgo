package cl

import (
	"go/token"
	"go/types"
	"slices"
	"strings"

	llssa "github.com/xgo-dev/llgo/ssa"
	"golang.org/x/tools/go/ssa"
)

type promotedMethodKey struct {
	method   *types.Func
	base     *types.Named
	indirect bool
	offset   uint64
}

type promotedMethod struct {
	path []int
	body llssa.Function
}

// Synthetic wrappers on *Outer receive a single opaque pointer. They select
// the embedded field, then follow the remaining selection to the declared
// method. The field must have the same type and actual offset. In particular,
// embedding T and *T requires different loads and nil checks. A value receiver
// can copy the entire outer object and cannot use this shortcut.
func (p *context) compilePromotedMethod(pkg llssa.Package, sel *types.Selection, f *ssa.Function) bool {
	index := sel.Index()
	if len(index) < 2 || !strings.HasPrefix(f.Synthetic, "wrapper for ") || p.needsLinkOnce(f) {
		return false
	}
	ptr, ok := sel.Recv().(*types.Pointer)
	if !ok {
		return false
	}
	outer, ok := ptr.Elem().(*types.Named)
	if !ok || outer.Obj().Pkg() != p.goTyps || outer.Obj().Parent() != p.goTyps.Scope() {
		return false
	}
	fields, ok := outer.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	// Linkname contracts require their own externally visible symbol.
	name := funcName(p.goTyps, f, false)
	if _, linked := p.prog.Linkname(name); linked {
		return false
	}
	base := types.Unalias(fields.Field(index[0]).Type())
	embedded, indirect := base.(*types.Pointer)
	if indirect {
		base = types.Unalias(embedded.Elem())
	}
	named, ok := base.(*types.Named)
	if !ok || hasTypeArgs(named) {
		return false
	}
	offset := p.prog.OffsetOf(p.type_(outer, llssa.GoDecl), index[0])
	key := promotedMethodKey{sel.Obj().(*types.Func), named, indirect, offset}
	previous, found := p.promotedMethods[key]
	if !found {
		fn, _, _ := p.compileFuncDecl(pkg, f)
		if fn != nil && fn.HasBody() {
			p.promotedMethods[key] = promotedMethod{index, fn}
		}
		return true
	}
	if !slices.Equal(previous.path, index) {
		return false
	}
	_, resolved, kind := p.funcName(f)
	if kind != goFunc || resolved != name {
		return false
	}
	fn := pkg.ShareMethodWrapper(name, f.Signature, previous.body)
	if fn == nil {
		return false
	}
	p.funcs[f] = fn
	return true
}

// promotedReceiverPrefix recognizes go/ssa's spill of a value receiver followed
// by the load of an embedded pointer. The spill and its address must be private
// to this projection. All later selections and nil checks stay in the wrapper.
func (p *context) promotedReceiverPrefix(f *ssa.Function) []ssa.Instruction {
	if p.promotedMethods == nil || p.safepointEntry || len(f.Blocks) != 1 ||
		!strings.HasPrefix(f.Synthetic, "wrapper for ") || f.Signature.Recv() == nil {
		return nil
	}
	in := f.Blocks[0].Instrs
	if len(in) < 4 {
		return nil
	}
	spill, ok := in[0].(*ssa.Alloc)
	if !ok || spill.Heap || len(*spill.Referrers()) != 2 {
		return nil
	}
	store, ok := in[1].(*ssa.Store)
	if !ok || store.Addr != spill || store.Val != f.Params[0] || singleNonDebugReferrer(f.Params[0]) != store {
		return nil
	}
	var base ssa.Value = spill
	for i := 2; i+1 < len(in); i++ {
		field, ok := in[i].(*ssa.FieldAddr)
		if !ok || field.X != base || singleNonDebugReferrer(field) != in[i+1] {
			return nil
		}
		if load, ok := in[i+1].(*ssa.UnOp); ok {
			if load.Op != token.MUL || load.X != field {
				return nil
			}
			if _, ok := types.Unalias(load.Type()).(*types.Pointer); !ok {
				return nil
			}
			return in[:i+2]
		}
		base = field
	}
	return nil
}
