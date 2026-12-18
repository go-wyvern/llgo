//go:build llgo && js && wasm && llgo.lli && llgo.wasmcompiler

package interp

import (
	"errors"
	"strings"
	"syscall/js"
	"unsafe"

	"github.com/xgo-dev/llgo/interp/internal/jsnative"
	"github.com/xgo-dev/llgo/interp/internal/llivm"
	llssa "github.com/xgo-dev/llgo/ssa"
)

// Native modules must use the same type descriptors, root chain and calling
// convention as their host. Consult the live instance on every compilation.
func (c *Context) compileJSModule(pkg *Package) ([]byte, error) {
	checked, err := c.CheckPackage("main", map[string][]byte{pkg.filename: pkg.source})
	if err != nil {
		return nil, err
	}
	input, err := checked.BuildSSA()
	if err != nil {
		return nil, err
	}
	exports := js.Global().Get("__llgoDynamic")
	if exports.Type() != js.TypeFunction || exports.Get("globals").Type() != js.TypeString {
		return nil, errors.New("interp: browser JIT requires a matching llgo.dylink host")
	}
	globals := make(map[string]bool)
	for _, name := range strings.Split(exports.Get("globals").String(), "\x00") {
		globals[name] = true
	}
	if err := c.runContext().Err(); err != nil {
		return nil, err
	}
	out, err := jsnative.Lower(input, checked.Syntax, c.Imports[llssa.PkgRuntime], globals)
	if err != nil {
		return nil, err
	}
	defer out.Prog.Dispose()
	if err := c.runContext().Err(); err != nil {
		return nil, err
	}
	return llivm.CompileModule(unsafe.Pointer(out.Module().C))
}
