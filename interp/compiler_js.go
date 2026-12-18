//go:build llgo && js && wasm && llgo.lli && llgo.wasmcompiler

package interp

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp/internal/jsimage"
	"github.com/xgo-dev/llgo/interp/internal/jsnative"
	"github.com/xgo-dev/llgo/interp/internal/llivm"
	llssa "github.com/xgo-dev/llgo/ssa"
	"github.com/xgo-dev/llvm"
)

// Collect the frontend graphs after the lowering frame has returned and
// disposed its LLVM context. Do this at the compile boundary, never when
// loading a saved module or in the middle of a frame.
func (c *Context) compileJSModule(pkg *Package) ([]byte, error) {
	image, err := c.emitJSModule(pkg)
	// The one-shot compiler worker owns this heap until its build callback
	// returns. Copy out only the module, never a view into linear memory.
	// A normal host keeps the image and still needs the collection below.
	if err == nil {
		if publish := js.Global().Get("__llgoDynamic").Get("publishModule"); publish.Type() == js.TypeFunction {
			data := js.Global().Get("Uint8Array").New(len(image))
			if js.CopyBytesToJS(data, image) != len(image) {
				return nil, errors.New("interp: short copy of compiled module")
			}
			publish.Invoke(data)
			return image, nil
		}
	}
	runtime.GC()
	return image, err
}

// Native modules must use the same type descriptors, root chain and calling
// convention as their host. Consult the live instance on every compilation.
func (c *Context) emitJSModule(pkg *Package) ([]byte, error) {
	exports := js.Global().Get("__llgoDynamic")
	if exports.Type() != js.TypeFunction || exports.Get("globals").Type() != js.TypeString {
		return nil, errors.New("interp: browser JIT requires a matching llgo.dylink host")
	}
	// The worker may subscribe to completed frontend stages. The Go input
	// has already passed LoadFile's main-package validation at this point.
	progress := exports.Get("compileProgress")
	mark := func(stage string) {
		if progress.Type() == js.TypeFunction {
			progress.Invoke(stage)
		}
	}
	mark("go")
	checked, err := c.CheckPackage("main", map[string][]byte{pkg.filename: pkg.source})
	if err != nil {
		return nil, err
	}
	globals := make(map[string]bool)
	for _, name := range strings.Split(exports.Get("globals").String(), "\x00") {
		globals[name] = true
	}
	if err := c.runContext().Err(); err != nil {
		return nil, err
	}
	var noRecover map[string]bool
	if names := exports.Get("noRecover"); names.Type() == js.TypeString {
		noRecover = make(map[string]bool)
		for _, name := range strings.Split(names.String(), "\x00") {
			noRecover[name] = true
		}
	}
	level := uint32(2)
	if value := exports.Get("optLevel"); value.Type() == js.TypeNumber {
		level = uint32(value.Int())
	}
	var leaves []byte
	if value := exports.Get("noSuspend"); value.Type() == js.TypeString {
		leaves = []byte(value.String())
	}
	stats := exports.Get("compileStats")
	state := exports.Get("editState")
	driver := moduleCompiler{
		context: c, globals: globals, noRecover: noRecover, leaves: leaves,
		level: level, stats: stats, mark: mark,
	}
	if state.Type() == js.TypeObject && state.Get("functionMode").Truthy() {
		return driver.compileEditable(pkg, checked, state)
	}
	checked, edits, reused := c.prepareEdit(state, pkg, checked)
	if reused != nil {
		mark("reused")
		return reused, c.runContext().Err()
	}
	return driver.build(checked, edits, nil, false)
}

type moduleCompiler struct {
	context            *Context
	globals, noRecover map[string]bool
	leaves             []byte
	level              uint32
	stats              js.Value
	mark               func(string)
	symbols            []string
}

func (d *moduleCompiler) fallback(reason string) {
	if d.stats.Type() == js.TypeObject {
		d.stats.Set("fallback", reason)
	}
}

// compileEditable first tries a patch, then a fresh editable image. If
// isolation itself fails, use the ordinary compiler without caching it.
func (d *moduleCompiler) compileEditable(pkg *Package, checked *CheckedPackage, state js.Value) ([]byte, error) {
	if !d.globals["__llgo_module_nocallers"] {
		d.fallback("function edits require llgo.wasm.nocallers")
		return d.build(checked, nil, nil, false)
	}
	c := d.context
	archive := workerArchive.key(c.Imports)
	previous := ""
	if prev := state.Get("previous"); prev.Type() == js.TypeString {
		previous = prev.String()
	}
	for {
		plan := planFunctions(pkg, checked, archive)
		if plan == nil {
			d.fallback("unsupported declarations or import archive")
			break
		}
		selected, update := plan.selectBodies(previous)
		if update {
			plan.restrict(selected)
		} else if previous != "" {
			d.fallback("declarations, file or import archive changed")
		}
		data, err := d.functions(checked, plan, selected, update, state)
		if err == nil {
			state.Set("key", plan.key)
			state.Set("reused", update)
			if update {
				d.mark("reused")
			}
			return data, nil
		}
		if cancelled := c.runContext().Err(); cancelled != nil {
			return nil, cancelled
		}
		d.fallback(err.Error())
		// Reparse before retrying. The filtered AST and any state created
		// while lowering the failed build cannot be reused.
		checked, err = c.CheckPackage("main", map[string][]byte{pkg.filename: pkg.source})
		if err != nil {
			return nil, err
		}
		if !update {
			break
		}
		previous = ""
	}
	return d.build(checked, nil, nil, false)
}

func (d *moduleCompiler) functions(checked *CheckedPackage, plan *functionPlan, selected map[string]bool, update bool, state js.Value) ([]byte, error) {
	var base []byte
	if update {
		old := state.Get("image")
		if old.Type() != js.TypeObject {
			return nil, errors.New("missing function base")
		}
		base = make([]byte, old.Length())
		if js.CopyBytesToGo(base, old) != len(base) {
			return nil, errors.New("short function base")
		}
	}
	var image []byte
	if len(selected) == 0 {
		image = base
	} else {
		var err error
		image, err = d.build(checked, nil, selected, update)
		if err != nil {
			return nil, err
		}
		if update {
			if d.stats.Type() == js.TypeObject {
				d.stats.Set("patchBytes", len(image))
			}
			image, err = jsimage.ReplaceFunctions(base, image, d.symbols)
			if err != nil {
				return nil, err
			}
		}
	}
	if d.stats.Type() == js.TypeObject {
		names := js.Global().Get("Array").New()
		for _, n := range plan.names {
			if selected[n] {
				names.Call("push", n)
			}
		}
		d.stats.Set("compiledFunctions", names)
		d.stats.Set("reusedFunctions", len(plan.names)-len(selected))
	}
	return image, d.context.runContext().Err()
}

// A top-level Go function and its nested closures form one replacement
// unit. Keep the closure ABI private to the enclosing body.
func functionSymbols(m llvm.Module, selected map[string]bool) []string {
	var symbols []string
	for f := m.FirstFunction(); !f.IsNil(); f = llvm.NextFunction(f) {
		if f.IsDeclaration() {
			continue
		}
		name := f.Name()
		root, _, _ := strings.Cut(name, "$")
		if selected[root] {
			symbols = append(symbols, name)
		}
	}
	slices.Sort(symbols)
	return symbols
}

func (d *moduleCompiler) build(checked *CheckedPackage, edits *editPlan, selected map[string]bool, update bool) ([]byte, error) {
	c := d.context
	input, err := checked.BuildSSA()
	if err != nil {
		return nil, err
	}
	d.mark("ssa")
	if err := c.runContext().Err(); err != nil {
		return nil, err
	}
	rt := c.Imports[llssa.PkgRuntime]
	var out llssa.Package
	switch {
	case update:
		out, err = jsnative.LowerFunctions(input, checked.Syntax, rt, d.globals, d.noRecover, selected)
	case selected != nil:
		out, err = jsnative.LowerEditable(input, checked.Syntax, rt, d.globals, d.noRecover, selected)
	default:
		out, err = jsnative.Lower(input, checked.Syntax, rt, d.globals, d.noRecover)
	}
	if err != nil {
		return nil, err
	}
	if err := c.runContext().Err(); err != nil {
		out.Prog.Dispose()
		return nil, err
	}
	if edits != nil {
		if err := edits.materialize(out.Module()); err != nil {
			out.Prog.Dispose()
			return nil, err
		}
	}
	d.symbols = nil
	if selected != nil {
		d.symbols = functionSymbols(out.Module(), selected)
		for name := range selected {
			if _, found := slices.BinarySearch(d.symbols, name); !found {
				out.Prog.Dispose()
				return nil, errors.New("missing editable function " + name)
			}
		}
	}
	d.mark("ir")
	level, stats := d.level, d.stats
	var profile llivm.Profile
	var report *llivm.Profile
	if stats.Type() == js.TypeObject {
		report = &profile
	}
	image, err := llivm.CompileModule(out, report, level, d.leaves, []byte(strings.Join(d.symbols, "\x00")), update)
	if report == nil {
		return image, err
	}
	if err == nil {
		stats.Set("optLevel", int(level))
		stats.Set("functions", profile.Functions)
		stats.Set("verifyMs", profile.VerifyMs)
		stats.Set("optimizeMs", profile.OptimizeMs)
		stats.Set("optimizedFunctions", profile.OptimizedFunctions)
		stats.Set("codegenMs", profile.CodegenMs)
		stats.Set("objectBytes", profile.ObjectBytes)
		stats.Set("linkMs", profile.LinkMs)
		stats.Set("linkedBytes", profile.LinkedBytes)
		stats.Set("disposeMs", profile.DisposeMs)
		stats.Set("asyncifyMs", profile.AsyncifyMs)
		stats.Set("leafImports", int(profile.LeafImports))
	}
	return image, err
}
