//go:build darwin && arm64 && cgo && !ios && !llgo

package interp

import (
	_ "embed"
	"fmt"
	"maps"
	"path/filepath"

	"github.com/xgo-dev/llgo/interp/internal/jsimage"
	"github.com/xgo-dev/llgo/jit"
)

//go:embed internal/hostwire/client_darwin.go
var nativeClient []byte

func (c *Context) native() *jit.Context {
	compiler := jit.NewContext()
	compiler.ReportExit = true
	compiler.Dir, compiler.Runner = c.Dir, c.Runner
	compiler.Stdin, compiler.Stdout, compiler.Stderr = c.Stdin, c.Stdout, c.Stderr
	return compiler
}

func (c *Context) compiler() (*jit.Context, error) {
	for _, pkg := range c.hosts {
		if pkg.browserOnly {
			return nil, fmt.Errorf("%w: host objects and events require js/wasm", ErrUnsupported)
		}
	}
	compiler := c.native()
	compiler.Packages = c.hosts.sources(map[string][]byte{"message.go": protocol, "client.go": nativeClient})
	if compiler.Packages[wirePath] != nil {
		compiler.ServeHost = maps.Clone(c.hosts).serve
	}
	return compiler, nil
}

func (c *Context) compile(pkg *Package) (program, error) {
	compiler, err := c.compiler()
	if err != nil {
		return nil, err
	}
	src, err := c.hosts.linkImports(pkg.source)
	if err != nil {
		return nil, err
	}
	return compiler.Build(filepath.Base(pkg.filename), src)
}

func (c *Context) compileIR(pkg *Package) ([]byte, error) {
	compiler, err := c.compiler()
	if err != nil {
		return nil, err
	}
	src, err := c.hosts.linkImports(pkg.source)
	if err != nil {
		return nil, err
	}
	return compiler.CompileIR(filepath.Base(pkg.filename), src)
}

func (c *Context) runIR(ir []byte) (int, error) {
	if jsimage.HasHeader(ir) {
		return 2, fmt.Errorf("%w: js/wasm image requires a js/wasm host", ErrUnsupported)
	}
	// A saved image may request bindings even when the new host has none.
	// Keep the dispatcher available to diagnose a missing registration.
	runner := c.native()
	runner.ServeHost = maps.Clone(c.hosts).serve
	return runner.RunIR(c.runContext(), ir, "main.go")
}
