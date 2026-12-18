package llitext

import (
	"go/token"

	"golang.org/x/tools/go/ssa"
)

// A single function literal registered in the entry block runs on every
// explicit return. A local panic can take the same path only when recovery
// is unconditional and the panic payload is observed solely via a nil test.
// This does not unwind through other functions or handle a host panic.
type deferredCall struct {
	target    *ssa.Function
	captures  []ssa.Value
	recovered *ssa.Call
}

func (c *compiler) registerDefer(x *ssa.Defer) {
	f := x.Call.StaticCallee()
	if x.Block().Index != 0 || c.defers[c.fn] != nil || x.DeferStack != nil || f == nil || f.Parent() != c.fn || len(f.Params) != 0 || f.Signature.Results().Len() != 0 || c.fn.Signature.Results().Len() != 0 {
		c.fail("defer outside a single entry-block deferred literal in a void function")
	}
	d := &deferredCall{target: f}
	c.defers[c.fn] = d
	if cl, ok := x.Call.Value.(*ssa.MakeClosure); ok {
		d.captures = cl.Bindings
	}
	for _, inst := range f.Blocks[0].Instrs {
		call, ok := inst.(*ssa.Call)
		if !ok {
			continue
		}
		b, ok := call.Call.Value.(*ssa.Builtin)
		if !ok || b.Name() != "recover" {
			continue
		}
		d.recovered = call
		break
	}
}

func (c *compiler) runDefer(panicking bool) {
	d := c.defers[c.fn]
	if d == nil || panicking && d.recovered == nil {
		c.fail("panic without a direct local recover")
	}
	flag := 0
	if panicking {
		flag = 1
	}
	// The two callback argument slots are unused by this zero-argument
	// literal. The first one carries the active panic bit.
	c.line("call i64 @%s(%s, i64 %d, i64 0)", quote(c.names[d.target]), c.args(d.captures, 4), flag)
}

// lowerRecover recognizes only the direct recover() == nil or != nil idiom.
// Any use of the payload or an indirect recover is deliberately rejected.
func (c *compiler) lowerRecover(x *ssa.Call) bool {
	d := c.defers[c.fn.Parent()]
	if d == nil || d.recovered != x {
		return false
	}
	refs := *x.Referrers()
	if len(refs) != 1 {
		c.fail("recover result outside a nil check")
	}
	op, ok := refs[0].(*ssa.BinOp)
	if !ok || op.Op != token.NEQ && op.Op != token.EQL {
		c.fail("recover result outside a nil check")
	}
	other := op.Y
	if other == x {
		other = op.X
	}
	if n, ok := other.(*ssa.Const); !ok || !n.IsNil() {
		c.fail("comparison of recovered value with a non-nil value")
	}
	return true
}

func deferredLiteral(x *ssa.MakeClosure) bool {
	refs := *x.Referrers()
	if len(refs) != 1 {
		return false
	}
	d, ok := refs[0].(*ssa.Defer)
	return ok && d.Call.Value == x
}
