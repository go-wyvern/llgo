package llitext

import (
	"fmt"
	"strings"

	"golang.org/x/tools/go/ssa"
)

func (c *compiler) args(args []ssa.Value, n int) string {
	if len(args) > n {
		c.fail("more than %d arguments", n)
	}
	vals := make([]string, n)
	for i := range vals {
		vals[i] = "i64 0"
		if i < len(args) {
			vals[i] = "i64 " + c.value(args[i])
		}
	}
	return strings.Join(vals, ", ")
}

func (c *compiler) closure(f *ssa.Function, bindings []ssa.Value) string {
	if f.Parent() == nil || c.names[f] == "" || len(bindings) != len(f.FreeVars) {
		c.fail("nonliteral callback %s", f)
	}
	return c.temp("call i64 @llgo_closure(ptr %s, %s)", c.literal(c.names[f]), c.args(bindings, 4))
}

func (c *compiler) call(x *ssa.Call) {
	call := x.Common()
	f, ok := call.Value.(*ssa.Function)
	if !ok || f.Pkg == nil {
		c.fail("dynamic call %s", call)
	}
	args := call.Args
	if f.Pkg == c.pkg {
		if c.names[f] == "" || f.Parent() != nil {
			c.fail("call to %s", f)
		}
		c.line("%%%s = call i64 @%s(%s)", x.Name(), quote(c.names[f]), c.args(args, len(args)))
		return
	}
	if f.Name() == "init" {
		return
	}
	if f.Signature.Results().Len() > 1 {
		c.fail("host signature %s", f.Signature)
	}
	if f.Signature.Results().Len() == 1 {
		c.check(f.Signature.Results().At(0).Type())
	}
	name := f.Name()
	recv := "0"
	if f.Signature.Recv() != nil {
		recv = c.value(args[0])
		if _, ok := args[0].(*ssa.FieldAddr); ok {
			recv = c.temp("load i64, ptr %s", c.address(args[0]))
		}
		args = args[1:]
	} else {
		name = fmt.Sprintf("%s.%s", f.Pkg.Pkg.Path(), name)
	}
	c.line("%%%s = call i64 @llgo_invoke(ptr %s, i64 %s, %s)", x.Name(), c.literal(name), recv, c.args(args, 4))
}
