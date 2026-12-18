//go:build (!cgo || ios || llgo || (!darwin && !linux && !windows)) && !(llgo && js && wasm && llgo.lli && llgo.wasmcompiler)

package interp

func (c *Context) compileJSModule(*Package) ([]byte, error) { return nil, ErrUnsupported }
