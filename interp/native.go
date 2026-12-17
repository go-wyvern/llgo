//go:build darwin && arm64 && cgo && !ios && !llgo

package interp

import (
	"maps"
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

func (c *Context) compiler() *jit.Context {
	compiler := c.native()
	compiler.Packages = c.hosts.sources()
	if compiler.Packages[wirePath] != nil {
		compiler.ServeHost = maps.Clone(c.hosts).serve
	}
	return compiler
}

func (c *Context) compile(pkg *Package) (program, error) {
	return c.compiler().Build(filepath.Base(pkg.filename), pkg.source)
}

func (c *Context) compileIR(pkg *Package) ([]byte, error) {
	return c.compiler().CompileIR(filepath.Base(pkg.filename), pkg.source)
}

func (c *Context) runIR(ir []byte) (int, error) {
	// A saved image may request bindings even when the new host has none.
	// Keep the dispatcher available to diagnose a missing registration.
	runner := c.native()
	runner.ServeHost = maps.Clone(c.hosts).serve
	return runner.RunIR(c.runContext(), ir, "main.go")
}
