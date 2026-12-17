//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"

	"golang.org/x/mod/module"
)

// linkImports redirects only the main file's exact host imports. Putting the
// generated bindings in a separate module leaves the original module's other
// packages available to both the script and the bindings.
func (h hostPackages) linkImports(src []byte) ([]byte, error) {
	paths := make(map[string]string)
	for _, pkg := range h {
		if pkg.ImportPath != "" && pkg.ImportPath != pkg.Path {
			paths[pkg.ImportPath] = pkg.Path
		}
	}
	if len(paths) == 0 {
		return src, nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	// Splice the original bytes at physical offsets to keep aliases, comments
	// and source positions emitted by frontends (including //line) intact.
	f := fset.File(file.Pos())
	var out bytes.Buffer
	start := 0
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		if target, ok := paths[path]; ok {
			out.Write(src[start:f.Offset(spec.Path.Pos())])
			out.WriteString(strconv.Quote(target))
			start = f.Offset(spec.Path.End())
		}
	}
	if start == 0 {
		return src, nil
	}
	out.Write(src[start:])
	return out.Bytes(), nil
}

// wrapMain gives an application control over when to start its script.
// Both packages are compiled normally, so they share types and runtime
// state. Leave the script's imports and source directives intact.
func wrapMain(src []byte, path string) ([]byte, error) {
	if err := module.CheckImportPath(path); err != nil || path == "C" || path == "unsafe" || path == wirePath {
		return nil, fmt.Errorf("interp: invalid bootstrap package %q", path)
	}
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "main.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	alias := "__llgoBootstrap"
	for bytes.Contains(src, []byte(alias)) {
		alias += "_"
	}
	f := set.File(file.Pos())
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "main" || fn.Body == nil {
			continue
		}
		var out bytes.Buffer
		at := f.Offset(file.Name.End())
		begin, end := f.Offset(fn.Body.Lbrace)+1, f.Offset(fn.Body.Rbrace)
		out.Write(src[:at])
		fmt.Fprintf(&out, "; import %s %q", alias, path)
		out.Write(src[at:begin])
		fmt.Fprintf(&out, "%s.Main(func(){", alias)
		out.Write(src[begin:end])
		out.WriteString("})")
		out.Write(src[end:])
		return out.Bytes(), nil
	}
	return nil, fmt.Errorf("interp: missing main function")
}
