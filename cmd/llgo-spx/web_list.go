package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strconv"
)

// Fold immediate consumers of List.At without boxing the intermediate Value.
// Resolve identifiers in this single generated file to catch shadowed names
// inside callbacks. No import loading or SPX type checking is required.
func optimizeWebLists(src []byte) ([]byte, error) {
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "game.go", src, 0)
	if err != nil {
		return nil, err
	}
	hasSPX := false
	for _, imp := range file.Imports {
		if imp.Name == nil && imp.Path.Value == `"github.com/goplus/spx/v4"` {
			hasSPX = true
		}
		if imp.Name != nil && (imp.Name.Name == "." || imp.Name.Name == "int" || imp.Name.Name == "spx") {
			return src, nil
		}
	}
	if !hasSPX {
		return src, nil
	}

	// Only direct fields have a known List receiver and address. Do not
	// follow promoted fields, type aliases or user-defined List lookalikes.
	lists := make(map[string]map[string]bool)
	for _, decl := range file.Decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok || g.Tok != token.TYPE {
			continue
		}
		for _, spec := range g.Specs {
			t := spec.(*ast.TypeSpec)
			body, ok := t.Type.(*ast.StructType)
			if !ok || t.Assign.IsValid() || t.TypeParams != nil {
				continue
			}
			fields := make(map[string]bool)
			for _, f := range body.Fields.List {
				if types.ExprString(f.Type) == "spx.List" {
					for _, id := range f.Names {
						fields["this."+id.Name] = true
					}
				}
			}
			lists["*"+t.Name.Name] = fields
		}
	}

	offset := fs.File(file.Pos()).Offset
	var out bytes.Buffer
	last := 0
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Recv.NumFields() != 1 || fn.Body == nil {
			continue
		}
		recv := fn.Recv.List[0]
		fields := lists[types.ExprString(recv.Type)]
		if len(fields) == 0 || len(recv.Names) != 1 || recv.Names[0].Name != "this" || shadowsListNames(fn, recv) {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch call := n.(type) {
			case *ast.GoStmt, *ast.DeferStmt:
				return false // At must run before the deferred or concurrent call.
			case *ast.CallExpr:
				replacement := webListCall(call, fields, func(e ast.Expr) string {
					return string(src[offset(e.Pos()):offset(e.End())])
				})
				if replacement == "" {
					return true
				}
				start, end := offset(call.Pos()), offset(call.End())
				span := src[start:end]
				if bytes.ContainsAny(span, "\r\n") || bytes.Contains(span, []byte("/*")) {
					return false // Keep all comments, //line mappings and newlines.
				}
				out.Write(src[last:start])
				out.WriteString(replacement)
				last = end
				return false
			}
			return true
		})
	}
	if last == 0 {
		return src, nil
	}
	out.Write(src[last:])
	return out.Bytes(), nil
}

func shadowsListNames(fn *ast.FuncDecl, recv *ast.Field) bool {
	for n := range ast.Preorder(fn) {
		id, ok := n.(*ast.Ident)
		if !ok || id.Obj == nil || id.Obj.Decl == recv {
			continue
		}
		switch id.Name {
		case "this", "spx", "int":
			return true
		}
	}
	return false
}

func webListCall(call *ast.CallExpr, fields map[string]bool, text func(ast.Expr) string) string {
	outer, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || call.Ellipsis.IsValid() || len(call.Args) == 0 {
		return ""
	}
	at, ok := call.Args[0].(*ast.CallExpr)
	if !ok || at.Ellipsis.IsValid() || len(at.Args) != 1 {
		return ""
	}
	inner, ok := at.Fun.(*ast.SelectorExpr)
	if !ok || inner.Sel.Name != "At" || !fields[types.ExprString(inner.X)] {
		return ""
	}
	// Keep index evaluation single and synchronous. Only the built-in int
	// conversion is expected in addition to simple index arithmetic.
	index := at.Args[0]
	for n := range ast.Preorder(index) {
		switch x := n.(type) {
		case *ast.BasicLit, *ast.Ident, *ast.SelectorExpr, *ast.BinaryExpr, *ast.ParenExpr:
		case *ast.UnaryExpr:
			if x.Op != token.SUB && x.Op != token.ADD {
				return ""
			}
		case *ast.CallExpr:
			if types.ExprString(x.Fun) != "int" || len(x.Args) != 1 || x.Ellipsis.IsValid() {
				return ""
			}
		default:
			return ""
		}
	}
	if len(call.Args) == 1 && outer.Sel.Name == "Contains" && fields[types.ExprString(outer.X)] {
		return text(outer.X) + ".ContainsAt(&" + text(inner.X) + ", " + text(index) + ")"
	}
	if len(call.Args) == 2 && types.ExprString(outer) == "spx.Equal" {
		lit, ok := call.Args[1].(*ast.BasicLit)
		if ok && lit.Kind == token.INT {
			if _, err := strconv.ParseUint(lit.Value, 0, 8); err == nil {
				return text(inner.X) + ".EqualIntAt(" + text(index) + ", " + lit.Value + ")"
			}
		}
	}
	return ""
}
