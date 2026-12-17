//go:build !llgo || !js || !wasm || !llgo.dylink

package interp

func (c *Context) runJSModule([]byte) (int, error) { return 2, ErrUnsupported }
