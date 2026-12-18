package interp

import (
	"archive/zip"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/xgo-dev/llgo/internal/wasmmeta"
	"github.com/xgo-dev/llgo/interp/internal/llitext"
	"golang.org/x/mod/module"
	"golang.org/x/tools/go/gcexportdata"
	"golang.org/x/tools/go/ssa"
)

// Imports resolves exact Go import paths in memory. Use ReadImports for host
// packages. A checked source package can also be added under its Types.Path().
type Imports map[string]*types.Package

// Import implements types.Importer. The built-in unsafe package is always
// available. No files, environment variables or Go tools are consulted.
func (m Imports) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	p := m[path]
	if path == wasmmeta.RuntimePath || p == nil || p.Path() != path || !p.Complete() || p.Name() == "main" {
		return nil, fmt.Errorf("interp: package %q is not available for import", path)
	}
	return p, nil
}

// The one-shot compiler can fingerprint its original trusted archive.
// Other builds and nonincremental workers leave this nil.
var observeImports func(Imports, []byte)

// ReadImports decodes a trusted host archive produced by chore/wasmimports.
// Generate the archive and host with matching toolchains. Go export data is
// compiler input and must not come from an untrusted script.
func ReadImports(data []byte) (Imports, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("interp: read Go imports: %w", err)
	}
	roots, err := decodeImports(z)
	if err != nil {
		return nil, err
	}
	// External language frontends can add synthetic methods to named types.
	// Their method sets must never change the host ABI used by CheckPackage.
	if rt := roots[wasmmeta.RuntimePath]; rt != nil {
		external, err := decodeImports(z)
		if err != nil {
			return nil, err
		}
		for path, p := range external {
			if path != wasmmeta.RuntimePath {
				rt.Scope().Insert(types.NewPkgName(token.NoPos, rt, frontendKey+path, p))
			}
		}
	}
	if observeImports != nil {
		observeImports(roots, data)
	}
	return roots, nil
}

// The runtime is private to the compiler. Keep the copies on its scope so
// the public map contains only one entry for each package.
const frontendKey = "\x00frontend/"

func (m Imports) frontendImport(path string) (*types.Package, error) {
	p, err := m.Import(path)
	if err != nil {
		return nil, err
	}
	if rt := m[wasmmeta.RuntimePath]; rt != nil {
		if copy, ok := rt.Scope().Lookup(frontendKey + path).(*types.PkgName); ok {
			return copy.Imported(), nil
		}
	}
	return p, nil
}

func decodeImports(z *zip.Reader) (Imports, error) {
	if len(z.File) == 0 {
		return nil, fmt.Errorf("interp: empty Go imports archive")
	}
	fset := token.NewFileSet()
	// Decoders populate incomplete transitive packages too. Keep these for
	// type identity across roots, but only expose explicitly exported roots.
	deps := map[string]*types.Package{"unsafe": types.Unsafe}
	roots := make(Imports, len(z.File))
	for _, entry := range z.File {
		path, ok := strings.CutSuffix(entry.Name, ".gox")
		if !ok || path == "unsafe" || module.CheckImportPath(path) != nil || roots[path] != nil {
			return nil, fmt.Errorf("interp: invalid or duplicate Go import %q", entry.Name)
		}
		r, err := entry.Open()
		if err != nil {
			return nil, fmt.Errorf("interp: open Go import %q: %w", path, err)
		}
		pkg, err := gcexportdata.Read(r, fset, deps, path)
		r.Close()
		if err != nil {
			return nil, fmt.Errorf("interp: read Go import %q: %w", path, err)
		}
		roots[path] = pkg
		if path == wasmmeta.RuntimePath {
			if err := restoreRuntime(pkg); err != nil {
				return nil, err
			}
			continue
		}
		if _, err = roots.Import(path); err != nil {
			return nil, err
		}
	}
	// The metadata prelude populates deps but is not a source import.
	delete(roots, "internal/llgo/wasmimports")
	if len(roots) == 0 {
		return nil, fmt.Errorf("interp: no host packages in archive")
	}
	return roots, nil
}

// CheckedPackage retains the syntax and type information for one source
// snapshot. Syntax is ordered by filename. Positions refer to Fset.
type CheckedPackage struct {
	Fset      *token.FileSet
	Syntax    []*ast.File
	Types     *types.Package
	TypesInfo *types.Info
}

// CheckPackage parses and type-checks a Go package for the LLGo browser
// target. Supply the selected .go files for one package, using a path distinct
// from the imported packages. The caller selects files by build tags.
// CheckPackage does not run init functions or add the result to c.Imports.
func (c *Context) CheckPackage(path string, files map[string][]byte) (*CheckedPackage, error) {
	if path == "unsafe" || module.CheckImportPath(path) != nil {
		return nil, fmt.Errorf("interp: invalid package path %q", path)
	}
	// A second package at the same path could resolve a self-import against
	// stale declarations and silently split the identity of named types.
	if c.Imports[path] != nil {
		return nil, fmt.Errorf("interp: package %q already exists in imports", path)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("interp: no Go files for %q", path)
	}
	fset := token.NewFileSet()
	syntax := make([]*ast.File, 0, len(files))
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if filepath.Ext(name) != ".go" {
			return nil, fmt.Errorf("interp: expected a Go filename, got %q", name)
		}
		f, err := parser.ParseFile(fset, name, files[name], parser.ParseComments|parser.SkipObjectResolution|parser.AllErrors)
		if err != nil {
			return nil, err
		}
		syntax = append(syntax, f)
	}
	info := &types.Info{
		Types:        make(map[ast.Expr]types.TypeAndValue),
		Instances:    make(map[*ast.Ident]types.Instance),
		Defs:         make(map[*ast.Ident]types.Object),
		Uses:         make(map[*ast.Ident]types.Object),
		Implicits:    make(map[ast.Node]types.Object),
		Selections:   make(map[*ast.SelectorExpr]*types.Selection),
		Scopes:       make(map[ast.Node]*types.Scope),
		FileVersions: make(map[*ast.File]string),
	}
	// LLGo's browser targets have 64-bit Go words even with wasm32 memory.
	conf := types.Config{Importer: c.Imports, Sizes: types.SizesFor("gc", "wasm")}
	pkg, err := conf.Check(path, fset, syntax, info)
	if err != nil {
		return nil, err
	}
	return &CheckedPackage{Fset: fset, Syntax: syntax, Types: pkg, TypesInfo: info}, nil
}

// BuildSSA builds a fresh Go SSA package from the checked snapshot. Only
// the source package has function bodies. Imported packages provide host
// declarations. This step does not produce LLVM IR or execute any code.
func (p *CheckedPackage) BuildSSA() (pkg *ssa.Package, err error) {
	if p == nil || p.Fset == nil || p.Types == nil || p.TypesInfo == nil || len(p.Syntax) == 0 || p.Syntax[0] == nil {
		return nil, fmt.Errorf("interp: missing checked package")
	}
	// The SSA builder may panic on input it cannot represent. Keep source
	// diagnostics inside the interpreter even when no function was built.
	defer func() {
		if r := recover(); r != nil {
			pkg = nil
			err = fmt.Errorf("interp: %s: build Go SSA: %v", p.Fset.Position(p.Syntax[0].Pos()), r)
		}
	}()
	// Match internal/build's ssaBuildMode. The compiler package itself
	// depends on native LLVM bindings unavailable in the browser.
	prog := ssa.NewProgram(p.Fset, ssa.InstantiateGenerics|ssa.SanityCheckFunctions)
	var register func(*types.Package)
	register = func(pkg *types.Package) {
		for _, dep := range pkg.Imports() {
			if prog.Package(dep) == nil {
				prog.CreatePackage(dep, nil, nil, true)
				register(dep)
			}
		}
	}
	register(p.Types)
	pkg = prog.CreatePackage(p.Types, p.Syntax, p.TypesInfo, true)
	pkg.Build()
	return pkg, nil
}

// CompileLLI compiles one or more Go files in memory for the browser LLVM
// interpreter. It accepts the supported subset of Go in a single main package.
func (c *Context) CompileLLI(files map[string][]byte) ([]byte, error) {
	if err := c.checkMode(); err != nil {
		return nil, err
	}
	if err := c.runContext().Err(); err != nil {
		return nil, err
	}
	checked, err := c.CheckPackage("main", files)
	if err != nil {
		return nil, err
	}
	pkg, err := checked.BuildSSA()
	if err != nil {
		return nil, err
	}
	return llitext.Compile(pkg)
}

// Reattach unexported runtime helpers for LLGo. The runtime entry is
// available to the compiler but Imports.Import never exposes it to scripts.
func restoreRuntime(rt *types.Package) error {
	scope := rt.Scope()
	for _, name := range scope.Names() {
		obj := scope.Lookup(name)
		var decoded types.Object
		if key, ok := strings.CutPrefix(name, wasmmeta.TypePrefix); ok {
			p, ok := obj.Type().(*types.Pointer)
			if !ok || key == "" {
				return fmt.Errorf("interp: invalid runtime type metadata %s", name)
			}
			decoded = types.NewTypeName(token.NoPos, rt, key, p.Elem())
		} else if key, ok := strings.CutPrefix(name, wasmmeta.FuncPrefix); ok {
			sig, ok := obj.Type().(*types.Signature)
			if !ok || key == "" {
				return fmt.Errorf("interp: invalid runtime function metadata %s", name)
			}
			decoded = types.NewFunc(token.NoPos, rt, key, sig)
		} else {
			continue
		}
		// Named types reachable from exported fields may already be present.
		if scope.Lookup(decoded.Name()) == nil {
			scope.Insert(decoded)
		}
	}
	return nil
}
