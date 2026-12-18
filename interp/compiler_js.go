//go:build llgo && js && wasm && llgo.lli && llgo.wasmcompiler

package interp

import "github.com/xgo-dev/llgo/interp/internal/llivm"

// Browser JIT shares the interpreter frontend. Keep both LLVM IR and the
// relocatable object private to Compile. Only the final Wasm leaves the host.
func (c *Context) compileJSModule(pkg *Package) ([]byte, error) {
	ir, err := c.CompileLLI(map[string][]byte{pkg.filename: pkg.source})
	if err != nil {
		return nil, err
	}
	if err := c.runContext().Err(); err != nil {
		return nil, err
	}
	// A script uses the interpreter word ABI, including an i64 main that
	// calls init itself. Native LLGo dylink modules have void init and main.
	ir = append(ir, "\ndefine void @__llgo_script_v1() { ret void }\n"...)
	return llivm.CompileWasm(ir)
}
