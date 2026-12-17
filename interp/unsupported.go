//go:build !darwin || !arm64 || !cgo || ios || llgo

package interp

// Loading source is portable. Keep native LLVM and process management
// out of builds that cannot run the native executor.
func (c *Context) compile(*Package) (program, error) { return nil, ErrUnsupported }

func (c *Context) compileIR(*Package) ([]byte, error) { return nil, ErrUnsupported }
func (c *Context) runIR([]byte) (int, error)          { return 2, ErrUnsupported }
