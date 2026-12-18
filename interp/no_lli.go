//go:build !llgo || !js || !wasm || !llgo.lli

package interp

func (c *Context) runLLI([]byte) (int, error) { return 2, ErrUnsupported }
