//go:build darwin && arm64 && cgo && !ios && !llgo

package interp

import (
	"path/filepath"

	"github.com/xgo-dev/llgo/jit"
)

func (c *Context) native() *jit.Context {
	compiler := jit.NewContext()
	compiler.ReportExit = true
	compiler.Dir, compiler.Runner = c.Dir, c.Runner
	compiler.Stdin, compiler.Stdout, compiler.Stderr = c.Stdin, c.Stdout, c.Stderr
	return compiler
}

func (c *Context) compile(pkg *Package) (program, error) {
	return c.native().Build(filepath.Base(pkg.filename), pkg.source)
}

func (c *Context) compileIR(pkg *Package) ([]byte, error) {
	return c.native().CompileIR(filepath.Base(pkg.filename), pkg.source)
}

func (c *Context) runIR(ir []byte) (int, error) {
	return c.native().RunIR(c.runContext(), ir, "main.go")
}
