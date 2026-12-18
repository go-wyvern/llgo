package llitext

import (
	"go/constant"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

func basicNumeric(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && (b.Info()&(types.IsInteger|types.IsBoolean) != 0 || b.Kind() == types.Float64)
}

func width(t types.Type) int64 {
	return types.SizesFor("gc", "wasm").Sizeof(t) * 8
}

func unsigned(t types.Type) bool {
	return t.Underlying().(*types.Basic).Info()&types.IsUnsigned != 0
}

func (c *compiler) assign(v ssa.Value, value string) {
	bits := width(v.Type())
	if bits < 64 {
		a := c.temp("trunc i64 %s to i%d", value, bits)
		op := "sext"
		if unsigned(v.Type()) {
			op = "zext"
		}
		c.line("%%%s = %s i%d %s to i64", v.Name(), op, bits, a)
	} else {
		c.line("%%%s = add i64 %s, 0", v.Name(), value)
	}
}

func (c *compiler) unary(x *ssa.UnOp) {
	if x.Op == token.MUL {
		if c.localStruct(x.Type()) != nil {
			c.snapshot(x, c.address(x.X))
		} else {
			c.line("%%%s = load i64, ptr %s", x.Name(), c.address(x.X))
		}
		return
	}
	a := c.value(x.X)
	switch x.Op {
	case token.NOT:
		c.line("%%%s = xor i64 %s, 1", x.Name(), a)
	case token.XOR:
		c.assign(x, c.temp("xor i64 %s, -1", a))
	case token.SUB:
		if x.Type().Underlying() == types.Typ[types.Float64] {
			c.line("%%%s = xor i64 %s, -9223372036854775808", x.Name(), a)
			return
		}
		if !basicNumeric(x.Type()) {
			c.fail("negation of %s", x.Type())
		}
		c.assign(x, c.temp("sub i64 0, %s", a))
	default:
		c.fail("unary operation %s", x.Op)
	}
}

func (c *compiler) convert(x *ssa.Convert) {
	a, b := x.X.Type().Underlying(), x.Type().Underlying()
	if !basicNumeric(a) || !basicNumeric(b) {
		c.fail("conversion %s to %s", a, b)
	}
	if a == types.Typ[types.Float64] && b == types.Typ[types.Int] {
		val := c.temp("bitcast i64 %s to double", c.value(x.X))
		// Avoid LLVM poison for non-finite and out-of-range operands.
		lo := c.temp("fcmp oge double %s, 0xC3E0000000000000", val)
		hi := c.temp("fcmp olt double %s, 0x43E0000000000000", val)
		valid := c.temp("and i1 %s, %s", lo, hi)
		safe := c.temp("select i1 %s, double %s, double 0.0", valid, val)
		c.line("%%%s = fptosi double %s to i64", x.Name(), safe)
		return
	}
	if a == types.Typ[types.Float64] {
		c.fail("conversion %s to %s", a, b)
	}
	if b == types.Typ[types.Float64] {
		op := "sitofp"
		if unsigned(a) {
			op = "uitofp"
		}
		f := c.temp("%s i64 %s to double", op, c.value(x.X))
		c.line("%%%s = bitcast double %s to i64", x.Name(), f)
		return
	}
	c.assign(x, c.value(x.X))
}

var intOps = map[token.Token]string{token.ADD: "add", token.SUB: "sub", token.MUL: "mul", token.XOR: "xor", token.OR: "or", token.AND: "and"}
var cmpOps = map[token.Token]string{token.EQL: "eq", token.NEQ: "ne", token.GTR: "gt", token.LSS: "lt", token.GEQ: "ge", token.LEQ: "le"}
var floatOps = map[token.Token]string{token.ADD: "fadd", token.SUB: "fsub", token.MUL: "fmul", token.QUO: "fdiv"}

func (c *compiler) binary(x *ssa.BinOp) {
	t := x.X.Type()
	if !basicNumeric(t) {
		c.fail("%s on %s", x.Op, t)
	}
	a, b := c.value(x.X), c.value(x.Y)
	cmp := cmpOps[x.Op]
	if t.Underlying() == types.Typ[types.Float64] {
		left, right := c.temp("bitcast i64 %s to double", a), c.temp("bitcast i64 %s to double", b)
		if cmp != "" {
			pred := "o" + cmp
			if cmp == "ne" {
				pred = "une"
			}
			bit := c.temp("fcmp %s double %s, %s", pred, left, right)
			c.line("%%%s = zext i1 %s to i64", x.Name(), bit)
			return
		}
		op := floatOps[x.Op]
		if op == "" {
			c.fail("floating operator %s", x.Op)
		}
		d := c.temp("%s double %s, %s", op, left, right)
		c.line("%%%s = bitcast double %s to i64", x.Name(), d)
		return
	}
	sign := "s"
	if unsigned(t) {
		sign = "u"
	}
	if cmp != "" {
		if cmp != "eq" && cmp != "ne" {
			cmp = sign + cmp
		}
		bit := c.temp("icmp %s i64 %s, %s", cmp, a, b)
		c.line("%%%s = zext i1 %s to i64", x.Name(), bit)
		return
	}
	op := intOps[x.Op]
	switch x.Op {
	case token.AND_NOT:
		op = "and"
		b = c.temp("xor i64 %s, -1", b)
	case token.QUO, token.REM:
		d, ok := x.Y.(*ssa.Const)
		if !ok || constant.Sign(d.Value) == 0 {
			c.fail("potential divide by zero")
		}
		if b == "-1" {
			if x.Op == token.REM {
				c.assign(x, "0")
			} else {
				c.assign(x, c.temp("sub i64 0, %s", a))
			}
			return
		}
		op = sign + "div"
		if x.Op == token.REM {
			op = sign + "rem"
		}
	case token.SHL, token.SHR:
		n, ok := x.Y.(*ssa.Const)
		if !ok {
			c.fail("variable shift")
		}
		count, ok := constant.Uint64Val(n.Value)
		if !ok || count >= 64 {
			c.fail("shift of 64 or more")
		}
		op = "shl"
		if x.Op == token.SHR {
			op = "ashr"
			if unsigned(t) {
				op = "lshr"
			}
		}
	}
	if op == "" {
		c.fail("operator %s", x.Op)
	}
	c.assign(x, c.temp("%s i64 %s, %s", op, a, b))
}
