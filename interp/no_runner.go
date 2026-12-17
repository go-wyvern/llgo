//go:build (!darwin || !arm64 || !cgo || ios || llgo) && !(js && wasm)

package interp

func (c *Context) runIR([]byte) (int, error) { return 2, ErrUnsupported }
