//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp

import (
	"bytes"
	"go/parser"
	"go/token"
	"strconv"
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
