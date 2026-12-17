//go:build darwin && arm64 && cgo && !ios && !llgo

package interp

import (
	"path/filepath"

	"github.com/xgo-dev/llgo/jit"
)

func (c *Context) compile(pkg *Package) (program, error) {
	compiler := jit.NewContext()
	compiler.ReportExit = true
	compiler.Dir, compiler.Runner = c.Dir, c.Runner
	compiler.Stdin, compiler.Stdout, compiler.Stderr = c.Stdin, c.Stdout, c.Stderr
	return compiler.Build(filepath.Base(pkg.filename), pkg.source)
}
