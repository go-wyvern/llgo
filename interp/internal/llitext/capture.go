package llitext

import (
	"go/token"
	"go/types"
	"slices"

	"golang.org/x/tools/go/ssa"
)

// The SSA builder spills captured parameters to heap cells, even when the
// parameter is never reassigned. Forward the original word across closures
// only if every use reads the cell, including in nested function literals.
// A captured pointer can still be used to mutate the object it points to.
func (c *compiler) captureParameter(a *ssa.Alloc) bool {
	if !a.Heap || a.Block().Index != 0 {
		return false
	}
	switch pointerElem(a.Type()).Underlying().(type) {
	case *types.Basic, *types.Pointer:
	default:
		return false
	}
	code := a.Block().Instrs
	i := slices.Index(code, ssa.Instruction(a))
	if i < 0 || i+1 == len(code) {
		return false
	}
	init, ok := code[i+1].(*ssa.Store)
	if !ok || init.Addr != a {
		return false
	}
	p, ok := init.Val.(*ssa.Parameter)
	if !ok {
		return false
	}
	var captures []ssa.Value
	if !readOnlyCell(a, init, &captures) || len(captures) == 0 {
		return false
	}
	c.values[a] = c.value(p)
	if c.byValue == nil {
		c.byValue = make(map[ssa.Value]bool)
	}
	c.byValue[a] = true
	for _, v := range captures {
		c.byValue[v] = true
	}
	return true
}

func readOnlyCell(v ssa.Value, init *ssa.Store, captures *[]ssa.Value) bool {
	for _, user := range *v.Referrers() {
		switch u := user.(type) {
		case *ssa.Store:
			if u != init {
				return false
			}
		case *ssa.UnOp:
			if u.Op != token.MUL {
				return false
			}
		case *ssa.MakeClosure:
			f, ok := u.Fn.(*ssa.Function)
			if !ok || f.Parent() != v.Parent() {
				return false
			}
			for i, slot := range u.Bindings {
				if slot == v {
					free := f.FreeVars[i]
					if !readOnlyCell(free, nil, captures) {
						return false
					}
					*captures = append(*captures, free)
				}
			}
		case *ssa.DebugRef:
		default:
			return false
		}
	}
	return true
}
