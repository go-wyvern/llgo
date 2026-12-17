//go:build !darwin || !arm64 || !cgo || ios || llgo

package interp

// The native runner is available only on Darwin/arm64 with cgo.
func (c *Context) compile(*Package) (program, error) { return nil, ErrUnsupported }

func (c *Context) compileIR(*Package) ([]byte, error) { return nil, ErrUnsupported }
