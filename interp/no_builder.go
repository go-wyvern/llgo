//go:build !cgo || ios || llgo || (!darwin && !linux && !windows)

package interp

func (c *Context) compileJSIR(*Package) ([]byte, error)     { return nil, ErrUnsupported }
func (c *Context) compileJSModule(*Package) ([]byte, error) { return nil, ErrUnsupported }
