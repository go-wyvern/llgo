//go:build llgo && js && wasm && llgo.lli && llgo.wasmcompiler

package interp

import (
	"errors"
	"runtime"
	"strings"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp/internal/jsnative"
	"github.com/xgo-dev/llgo/interp/internal/llivm"
	llssa "github.com/xgo-dev/llgo/ssa"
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
	checked, edits, reused := c.prepareEdit(exports.Get("editState"), pkg, checked)
	if reused != nil {
		mark("reused")
		return reused, c.runContext().Err()
	}
	input, err := checked.BuildSSA()
	if err != nil {
		return nil, err
	}
	mark("ssa")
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
	out, err := jsnative.Lower(input, checked.Syntax, c.Imports[llssa.PkgRuntime], globals, noRecover)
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
	mark("ir")
	level := uint32(2)
	if value := exports.Get("optLevel"); value.Type() == js.TypeNumber {
		level = uint32(value.Int())
	}
	var leaves []byte
	if value := exports.Get("noSuspend"); value.Type() == js.TypeString {
		leaves = []byte(value.String())
	}
	stats := exports.Get("compileStats")
	if stats.Type() != js.TypeObject {
		return llivm.CompileModule(out, nil, level, leaves)
	}
	var profile llivm.Profile
	image, err := llivm.CompileModule(out, &profile, level, leaves)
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
