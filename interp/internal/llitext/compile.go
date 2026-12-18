// Package llitext lowers a small, checked Go SSA subset to LLVM IR for the
// wasm32 interpreter. The host ABI uses one i64 per argument or result.
package llitext

import (
	"fmt"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ssa"
)

const header = `target datalayout = "e-m:e-p:32:32-p10:8:8-p20:8:8-i64:64-i128:128-f128:64-n32:64-S128-ni:1:10:20"
target triple = "wasm32-unknown-emscripten"

declare i64 @llgo_invoke(ptr, i64, i64, i64, i64, i64)
declare i64 @llgo_string(ptr, i64)
declare i64 @llgo_closure(ptr, i64, i64, i64, i64)

`

type compiler struct {
	pkg           *ssa.Package
	globals, code strings.Builder
	names         map[*ssa.Function]string
	values        map[ssa.Value]string
	byValue       map[ssa.Value]bool
	fn            *ssa.Function
	pos           token.Pos
	serial        int
	usesFill      bool
	literals      map[string]string
	defers        map[*ssa.Function]*deferredCall
}

// Compile emits a complete textual module or a positioned error for the first
// unsupported operation. Packages used as imports have already been initialized
// by the host. No call into the host takes place during compilation.
func Compile(pkg *ssa.Package) (ir []byte, err error) {
	if pkg == nil || pkg.Pkg == nil || pkg.Pkg.Name() != "main" || pkg.Func("main") == nil || pkg.Func("init") == nil || len(pkg.Func("main").Blocks) == 0 {
		return nil, fmt.Errorf("llitext: expected a built main package with func main()")
	}
	c := &compiler{pkg: pkg, names: make(map[*ssa.Function]string), values: make(map[ssa.Value]string), defers: make(map[*ssa.Function]*deferredCall), literals: make(map[string]string)}
	defer func() {
		if v := recover(); v != nil {
			e, ok := v.(unsupported)
			if !ok {
				err = fmt.Errorf("llitext: %s: invalid SSA: %v", c.position(), v)
				return
			}
			err = e.error
		}
	}()
	var funcs []*ssa.Function
	var add func(*ssa.Function)
	add = func(f *ssa.Function) {
		if _, ok := c.names[f]; ok {
			return
		}
		c.names[f] = f.String()
		funcs = append(funcs, f)
		for _, child := range f.AnonFuncs {
			add(child)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(pkg.Members)) {
		switch m := pkg.Members[name].(type) {
		case *ssa.Function:
			add(m)
		case *ssa.Type:
			if n, ok := m.Type().(*types.Named); ok && n.Obj().Pkg() == pkg.Pkg {
				for i := 0; i < n.NumMethods(); i++ {
					if method := pkg.Prog.FuncValue(n.Method(i)); method != nil {
						add(method)
					}
				}
			}
		case *ssa.Global:
			c.pos = m.Pos()
			g := c.storage(c.words(pointerElem(m.Type())))
			c.values[m] = "ptrtoint (ptr " + g + " to i64)"
		}
	}
	for _, f := range funcs {
		c.function(f)
		c.thunk(f)
	}
	if c.usesFill {
		c.code.WriteString(fillWords)
	}
	return []byte(header + c.globals.String() + c.code.String()), nil
}

type unsupported struct{ error }

func (c *compiler) position() token.Position {
	p := c.pos
	if !p.IsValid() {
		p = c.pkg.Func("main").Pos()
	}
	return c.pkg.Prog.Fset.Position(p)
}

func (c *compiler) fail(format string, args ...any) {
	panic(unsupported{fmt.Errorf("llitext: %s: unsupported %s", c.position(), fmt.Sprintf(format, args...))})
}

func (c *compiler) global(def string) string {
	c.serial++
	name := "@g" + strconv.Itoa(c.serial)
	fmt.Fprintf(&c.globals, "%s = private %s\n", name, def)
	return name
}

// LLVM string constants escape individual bytes, including embedded NULs.
func (c *compiler) literal(s string) string {
	if name, ok := c.literals[s]; ok {
		return name
	}
	name := c.global(fmt.Sprintf("constant [%d x i8] c%s", len(s)+1, quote(s+"\x00")))
	c.literals[s] = name
	return name
}

func (c *compiler) line(format string, args ...any) { fmt.Fprintf(&c.code, "  "+format+"\n", args...) }
func (c *compiler) temp(format string, args ...any) string {
	c.serial++
	v := "r" + strconv.Itoa(c.serial)
	c.line("%%"+v+" = "+format, args...)
	return "%" + v
}

func (c *compiler) function(f *ssa.Function) {
	c.fn, c.pos = f, f.Pos()
	if len(f.Blocks) == 0 || f.Signature.Results().Len() > 1 || f.Signature.Variadic() {
		c.fail("function %s", f)
	}
	if f.Signature.Results().Len() == 1 {
		c.check(f.Signature.Results().At(0).Type())
	}
	// An anonymous callback receives four capture slots and two arguments.
	offset, n := 0, len(f.Params)
	if f.Parent() != nil {
		if len(f.FreeVars) > 4 || n > 2 {
			c.fail("callback arity for %s", f)
		}
		offset, n = 4, 6
		for i, v := range f.FreeVars {
			c.values[v] = fmt.Sprintf("%%p%d", i)
		}
	}
	for i, v := range f.Params {
		c.check(v.Type())
		c.values[v] = fmt.Sprintf("%%p%d", offset+i)
	}
	params := make([]string, n)
	for i := range params {
		params[i] = fmt.Sprintf("i64 %%p%d", i)
	}
	fmt.Fprintf(&c.code, "\ndefine i64 @%s(%s) {\n", quote(c.names[f]), strings.Join(params, ", "))
	for _, b := range f.Blocks {
		fmt.Fprintf(&c.code, "b%d:\n", b.Index)
		if b.Index == 0 && f == c.pkg.Func("main") {
			c.classes()
			c.line("call i64 @\"main.init\"()")
		}
		for i := 0; i < len(b.Instrs); {
			inst := b.Instrs[i]
			if _, ok := inst.(*ssa.IndexAddr); ok {
				if n := c.fillRun(b.Instrs[i:]); n != 0 {
					i += n
					continue
				}
			}
			i++
			c.pos = inst.Pos()
			if !c.pos.IsValid() {
				c.pos = f.Pos()
			}
			c.instruction(inst)
		}
	}
	c.code.WriteString("}\n")
}

func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		if s[i] < 32 || s[i] > 126 || s[i] == '"' || s[i] == '\\' {
			fmt.Fprintf(&b, "\\%02X", s[i])
		} else {
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Scalars occupy one word. Strings, imported pointers and callbacks cross
// the host boundary by handle.
func (c *compiler) check(t types.Type) {
	switch v := types.Unalias(t).Underlying().(type) {
	case *types.Basic:
		if v.Info()&(types.IsInteger|types.IsBoolean|types.IsString) != 0 || v.Kind() == types.Float64 {
			return
		}
	case *types.Pointer, *types.Signature, *types.Slice, *types.Interface, *types.Struct:
		return
	}
	c.fail("type %s", t)
}

func (c *compiler) value(v ssa.Value) string {
	if name := c.values[v]; name != "" {
		return name
	}
	switch x := v.(type) {
	case *ssa.Const:
		if x.IsNil() {
			c.check(x.Type())
			return "0"
		}
		switch x.Value.Kind() {
		case constant.Bool:
			if constant.BoolVal(x.Value) {
				return "1"
			}
			return "0"
		case constant.Int:
			return x.Value.ExactString()
		case constant.Float:
			if !types.Identical(x.Type().Underlying(), types.Typ[types.Float64]) {
				c.fail("constant type %s", x.Type())
			}
			f, _ := constant.Float64Val(x.Value)
			return strconv.FormatUint(math.Float64bits(f), 10)
		case constant.String:
			s := constant.StringVal(x.Value)
			return c.temp("call i64 @llgo_string(ptr %s, i64 %d)", c.literal(s), len(s))
		}
	case *ssa.Function:
		return c.closure(x, nil)
	case *ssa.Global:
		c.fail("imported global %s", x)
	}
	return "%" + v.Name()
}

// A host handle is opaque. Only these cells come from our LLVM module.
func (c *compiler) address(v ssa.Value) string {
	switch v.(type) {
	case *ssa.Alloc, *ssa.FreeVar, *ssa.Global, *ssa.IndexAddr, *ssa.FieldAddr:
		return c.temp("inttoptr i64 %s to ptr", c.value(v))
	}
	if c.localStruct(pointerElem(v.Type())) != nil {
		return c.temp("inttoptr i64 %s to ptr", c.value(v))
	}
	c.fail("dereference of %s", v)
	return ""
}

func (c *compiler) instruction(inst ssa.Instruction) {
	switch x := inst.(type) {
	case *ssa.Jump:
		c.line("br label %%b%d", x.Block().Succs[0].Index)
	case *ssa.If:
		cond := c.temp("icmp ne i64 %s, 0", c.value(x.Cond))
		c.line("br i1 %s, label %%b%d, label %%b%d", cond, x.Block().Succs[0].Index, x.Block().Succs[1].Index)
	case *ssa.Return:
		v := "0"
		if len(x.Results) > 0 {
			v = c.value(x.Results[0])
		}
		c.line("ret i64 %s", v)
	case *ssa.Store:
		if !c.byValue[x.Addr] {
			c.store(x)
		}
	case *ssa.Phi:
		if !basicNumeric(x.Type()) {
			c.fail("phi of type %s", x.Type())
		}
		incoming := make([]string, len(x.Edges))
		for i, v := range x.Edges {
			incoming[i] = fmt.Sprintf("[ %s, %%b%d ]", c.value(v), x.Block().Preds[i].Index)
		}
		c.line("%%%s = phi i64 %s", x.Name(), strings.Join(incoming, ", "))
	case *ssa.Alloc:
		if !c.captureParameter(x) {
			c.alloc(x)
		}
	case *ssa.FieldAddr:
		c.fieldAddr(x)
	case *ssa.Field:
		c.field(x)
	case *ssa.IndexAddr:
		c.indexAddr(x)
	case *ssa.Slice:
		c.pack(x)
	case *ssa.Call:
		if !c.lowerRecover(x) {
			c.call(x)
		}
	case *ssa.Defer:
		c.registerDefer(x)
	case *ssa.RunDefers:
		c.runDefer(false)
	case *ssa.MakeInterface:
		c.box(x)
	case *ssa.Panic:
		if _, ok := x.X.(*ssa.MakeInterface); !ok {
			c.fail("non-concrete panic payload")
		}
		c.runDefer(true)
		c.line("ret i64 0")
	case *ssa.MakeClosure:
		if deferredLiteral(x) {
			return
		}
		f, ok := x.Fn.(*ssa.Function)
		if !ok {
			c.fail("closure target %v", x.Fn)
		}
		c.line("%%%s = add i64 %s, 0", x.Name(), c.closure(f, x.Bindings))
	case *ssa.BinOp:
		if d := c.defers[c.fn.Parent()]; d != nil && d.recovered != nil && (x.X == d.recovered || x.Y == d.recovered) {
			flip := 0
			if x.Op == token.EQL {
				flip = 1
			}
			c.line("%%%s = xor i64 %%p4, %d", x.Name(), flip)
			return
		}
		c.binary(x)
	case *ssa.UnOp:
		if c.byValue[x.X] {
			c.line("%%%s = add i64 %s, 0", x.Name(), c.value(x.X))
		} else {
			c.unary(x)
		}
	case *ssa.Convert:
		c.convert(x)
	case *ssa.DebugRef:
	default:
		c.fail("%T (%s)", inst, inst)
	}
}
