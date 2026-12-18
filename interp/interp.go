// Package interp loads trusted single-file Go programs and runs them using
// LLGo. Use Compile and Run for reusable images or LoadFile, NewInterp
// and RunInterp to manage an instance. Native guests run in a separate
// process with the permissions of the caller.
package interp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
)

// Mode combines a compilation strategy with optional compatibility hints.
// Run always selects an execution backend from the saved program.
type Mode uint

const (
	// Auto uses Target, defaulting to a native JIT image on the desktop
	// and LLVM text on js/wasm.
	Auto Mode = 0
	// Interpreter emits wasm32 LLVM IR for an llgo.lli host.
	Interpreter Mode = 1 << 16
	// JIT builds a native JIT image on the desktop, or a dynamically
	// linked Wasm module when targeting the browser.
	JIT Mode = 1 << 17

	// SupportMultipleInterp requests independent instances. LLGo always
	// isolates instances, even when this bit is clear.
	SupportMultipleInterp Mode = 1 << 8
	// EnableCachedReg is a register caching hint. LLVM performs register
	// allocation itself, so the native backend does not need a register cache.
	EnableCachedReg Mode = 1 << 14
)

// TargetJSWasm selects a standalone browser image with an embedded
// JavaScript factory in Auto mode.
const TargetJSWasm = "js/wasm"

// TargetJSModule builds a relocatable Go main package for a compatible
// LLGo js/wasm host built with -tags=llgo.dylink. Only load trusted modules.
// They share all of the host's linear memory and its live Go runtime.
const TargetJSModule = "js/wasm-module"

// TargetLLI selects the in-process LLVM IR interpreter in LLGo browser
// hosts linked with llgo.lli. Only load trusted IR built for this host.
const TargetLLI = "js/wasm-lli"

// ErrUnsupported means there is no execution backend for this target.
var ErrUnsupported = errors.New("interp: execution is unavailable on this target")

// Context configures new interpreters. Dir is the module and working directory.
// Runner selects the native llgo-jit executable. RunContext, when non-nil,
// controls execution. Compile checks for cancellation before starting.
// Target selects a browser target for cross-compilation. Mode selects the
// strategy. Do not modify a Context during use.
type Context struct {
	// Imports provides type metadata for interpreted programs.
	Imports        Imports
	Mode           Mode
	Target         string
	Dir, Runner    string
	Stdin          *os.File
	Stdout, Stderr io.Writer
	RunContext     context.Context
	// ModuleHost optionally supplies the matching main Wasm binary during
	// TargetJSModule compilation. Reuse its types and drop their transitive
	// definitions before lowering the separately distributable package.
	ModuleHost []byte
	hosts      hostPackages
}

// NewContext creates a context with the process's standard streams.
// With no arguments it uses the default mode.
func NewContext(modes ...Mode) *Context {
	c := &Context{Runner: "llgo-jit", Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	for _, m := range modes {
		c.Mode |= m
	}
	return c
}

// Package is a read-only snapshot of a single main package. It owns no
// running guest or temporary files and can be used to create several instances.
type Package struct {
	filename string
	source   []byte
}

// LoadFile reads and parses a Go source file. A nil source reads filename
// relative to Dir. A string, []byte, *bytes.Buffer or io.Reader supplies the
// source directly. Import resolution and type checking happen in NewInterp
// using LLGo's target and module settings.
func (c *Context) LoadFile(filename string, src any) (*Package, error) {
	if filepath.Ext(filename) != ".go" {
		return nil, fmt.Errorf("interp: expected a Go filename, got %q", filename)
	}
	data, err := c.read(filename, src)
	if err != nil {
		return nil, fmt.Errorf("interp: load %s: %w", filename, err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), filename, data, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	if f.Name.Name != "main" {
		return nil, fmt.Errorf("interp: %s: expected package main, got %s", filename, f.Name.Name)
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "main" {
			continue
		}
		if fn.Body == nil || fn.Type.TypeParams != nil || fn.Type.Params.NumFields() != 0 || fn.Type.Results.NumFields() != 0 {
			return nil, fmt.Errorf("interp: %s: expected func main() with no arguments or results", filename)
		}
		return &Package{filename: filename, source: data}, nil
	}
	return nil, fmt.Errorf("interp: %s: missing func main()", filename)
}

func (c *Context) read(name string, src any) ([]byte, error) {
	switch s := src.(type) {
	case nil:
		if !filepath.IsAbs(name) {
			name = filepath.Join(c.Dir, name)
		}
		return os.ReadFile(name)
	case string:
		return []byte(s), nil
	case []byte:
		return bytes.Clone(s), nil
	case *bytes.Buffer:
		if s != nil {
			return bytes.Clone(s.Bytes()), nil
		}
	case io.Reader:
		return io.ReadAll(s)
	}
	return nil, fmt.Errorf("invalid source type %T", src)
}

// program separates the portable API from the native compiler and runner.
type program interface {
	RunAs(context.Context, string, ...string) (int, error)
	Shutdown()
	Close() error
}

// Interp is one prepared program. Close it when finished. Runs of the same
// instance must not overlap.
type Interp struct {
	owner *Context
	prog  program
}

func (c *Context) checkMode() error {
	if unknown := c.Mode &^ (Interpreter | JIT | SupportMultipleInterp | EnableCachedReg); unknown != 0 {
		return fmt.Errorf("interp: unsupported mode bits %#x", unknown)
	}
	if c.Mode&(Interpreter|JIT) == Interpreter|JIT {
		return errors.New("interp: Interpreter and JIT modes are mutually exclusive")
	}
	return nil
}

func (c *Context) runContext() context.Context {
	if c.RunContext != nil {
		return c.RunContext
	}
	return context.Background()
}

// CompileIR uses the original explicit Target selection.
//
// Deprecated: use Compile and Run for new code.
func (c *Context) CompileIR(filename string, source []byte) ([]byte, error) {
	return c.compileTarget(c.Target, filename, source)
}

func (c *Context) compileTarget(target, filename string, source []byte) ([]byte, error) {
	pkg, err := c.LoadFile(filename, source)
	if err != nil {
		return nil, err
	}
	if err := c.checkMode(); err != nil {
		return nil, err
	}
	var ir []byte
	switch target {
	case "":
		ir, err = c.compileIR(pkg)
	case TargetLLI:
		ir, err = c.CompileLLI(map[string][]byte{filename: pkg.source})
	case TargetJSWasm:
		ir, err = c.compileJSIR(pkg)
	case TargetJSModule:
		if len(c.hosts) != 0 {
			return nil, fmt.Errorf("interp: dynamic modules import linked Go packages directly")
		}
		ir, err = c.compileJSModule(pkg)
	default:
		return nil, fmt.Errorf("interp: unknown IR target %q", target)
	}
	if err != nil {
		return nil, fmt.Errorf("interp: compile %s: %w", filename, err)
	}
	return ir, nil
}

// RunIR runs a trusted image using the original explicit Target selection.
//
// Deprecated: use Run to select the backend from the image.
func (c *Context) RunIR(ir []byte) (int, error) {
	if err := c.checkMode(); err != nil {
		return 2, err
	}
	return c.runTarget(c.Target, ir)
}

// NewInterp compiles pkg without executing package initializers or main.
func (c *Context) NewInterp(pkg *Package) (*Interp, error) {
	if pkg == nil || pkg.filename == "" {
		return nil, errors.New("interp: missing package")
	}
	if err := c.checkMode(); err != nil {
		return nil, err
	}
	if c.Target != "" {
		return nil, fmt.Errorf("interp: target %q requires Compile or CompileIR", c.Target)
	}
	if c.Mode&Interpreter != 0 {
		return nil, errors.New("interp: use Compile for Interpreter mode")
	}
	p, err := c.compile(pkg)
	if err != nil {
		return nil, fmt.Errorf("interp: compile %s: %w", pkg.filename, err)
	}
	return &Interp{owner: c, prog: p}, nil
}

// LoadInterp loads source and prepares an interpreter. The caller owns it.
func (c *Context) LoadInterp(filename string, src any) (*Interp, error) {
	pkg, err := c.LoadFile(filename, src)
	if err != nil {
		return nil, err
	}
	return c.NewInterp(pkg)
}

// RunInterp starts the program with input as os.Args[0] followed by args.
// Each native run starts with fresh globals and calls init before main.
// Explicit os.Exit(n) returns (n, nil). An unrecovered panic returns (2, err).
// Cancellation returns (-1, ctx.Err()).
func (c *Context) RunInterp(i *Interp, input string, args []string) (int, error) {
	if i == nil || i.owner != c || i.prog == nil {
		return 2, errors.New("interp: expected an interpreter created by this context")
	}
	ctx := c.runContext()
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	return i.prog.RunAs(ctx, input, args...)
}

// RunPkg prepares, runs and releases a program.
func (c *Context) RunPkg(pkg *Package, input string, args []string) (int, error) {
	i, err := c.NewInterp(pkg)
	if err != nil {
		return 2, err
	}
	defer i.UnsafeRelease()
	return c.RunInterp(i, input, args)
}

// RunFile loads, runs and releases a program. See LoadFile for source forms.
func (c *Context) RunFile(filename string, src any, args []string) (int, error) {
	pkg, err := c.LoadFile(filename, src)
	if err != nil {
		return 2, err
	}
	return c.RunPkg(pkg, filename, args)
}

// RunFile creates a context for a single script. Reuse a Context to run
// additional scripts with the same configuration.
func RunFile(filename string, src any, args []string, mode Mode) (int, error) {
	return NewContext(mode).RunFile(filename, src, args)
}

// Abort stops the active run and waits for it to return. The instance
// can be run again.
func (i *Interp) Abort() { i.prog.Shutdown() }

// Close stops an active run and releases its resources. Close is idempotent.
func (i *Interp) Close() error { return i.prog.Close() }

// UnsafeRelease is the compatibility form of Close, discarding cleanup errors.
func (i *Interp) UnsafeRelease() { _ = i.Close() }
