package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
)

// SPX 4.0.4 implements Stop(ThisScript) as a panic caught by Procedure.
// Fold only the frontend's exact one-string-argument wrapper around such a
// method. Calls to the wrapper still evaluate their arguments, and direct
// calls to the decorated method must still stop the script.
func optimizeWebSource(src []byte) ([]byte, error) {
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, "game.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	hasSPX := false
	for _, imp := range file.Imports {
		if imp.Path.Value == `"github.com/goplus/spx/v4"` && imp.Name == nil {
			hasSPX = true
		}
	}
	if !hasSPX {
		return src, nil
	}

	games := make(map[string]bool)
	methods := make(map[string]*ast.FuncDecl)
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if t, ok := spec.(*ast.TypeSpec); ok && embedsSPXGame(t) {
					games["*"+t.Name.Name] = true
				}
			}
		case *ast.FuncDecl:
			// A user-defined Stop (even on a type alias) may have side effects.
			if d.Name.Name == "Stop" {
				return src, nil
			}
			if d.Recv == nil || d.Recv.NumFields() != 1 || d.Body == nil || d.Type.Results != nil {
				continue
			}
			recv := d.Recv.List[0]
			if len(recv.Names) != 1 || recv.Names[0].Name != "this" || d.Type.Params.NumFields() != 1 {
				continue
			}
			param := d.Type.Params.List[0]
			if len(param.Names) != 1 || types.ExprString(param.Type) != "string" {
				continue
			}
			switch param.Names[0].Name {
			case "spx", "this", "_":
				continue
			}
			methods[types.ExprString(recv.Type)+"."+d.Name.Name] = d
		}
	}

	out := bytes.Clone(src)
	for _, fn := range methods {
		receiver := types.ExprString(fn.Recv.List[0].Type)
		if !games[receiver] {
			continue
		}
		name := "_xgodeco_" + fn.Name.Name
		inner := methods[receiver+"."+name]
		if inner == nil || len(inner.Body.List) != 1 {
			continue
		}
		kind := singleArgument(inner.Body.List[0], "this.Stop")
		if kind == nil || types.ExprString(kind) != "spx.ThisScript" {
			continue
		}
		closure, ok := callThenReturn(fn.Body, "spx.Procedure").(*ast.FuncLit)
		if !ok || closure.Type.Params.NumFields() != 0 || closure.Type.Results != nil {
			continue
		}
		arg, ok := callThenReturn(closure.Body, "this."+name).(*ast.Ident)
		if !ok || arg.Name != fn.Type.Params.List[0].Names[0].Name {
			continue
		}

		// Preserve the nil receiver check from the promoted Stop method.
		// Patch in place in a copy so all following //line offsets survive.
		stmt := fn.Body.List[0]
		start := fs.PositionFor(stmt.Pos(), false).Offset
		end := fs.PositionFor(stmt.End(), false).Offset
		const guard = "_ = &this.Game"
		span := out[start:end]
		if bytes.Contains(span, []byte("/")) || bytes.ContainsAny(span[:len(guard)], "\r\n") {
			continue // Don't remove comments or line directives.
		}
		for i, b := range span {
			if b != '\n' && b != '\r' {
				span[i] = ' '
			}
		}
		copy(span, guard)
	}
	return out, nil
}

func embedsSPXGame(t *ast.TypeSpec) bool {
	s, ok := t.Type.(*ast.StructType)
	if !ok || t.TypeParams != nil || t.Assign.IsValid() {
		return false
	}
	embedded := false
	for _, f := range s.Fields.List {
		if len(f.Names) == 0 {
			if types.ExprString(f.Type) != "spx.Game" {
				return false
			}
			embedded = true
		}
		for _, name := range f.Names {
			if name.Name == "Stop" {
				return false
			}
		}
	}
	return embedded
}

func callThenReturn(body *ast.BlockStmt, callee string) ast.Expr {
	if len(body.List) != 2 {
		return nil
	}
	if ret, ok := body.List[1].(*ast.ReturnStmt); !ok || len(ret.Results) != 0 {
		return nil
	}
	return singleArgument(body.List[0], callee)
}

func singleArgument(stmt ast.Stmt, callee string) ast.Expr {
	s, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return nil
	}
	call, ok := s.X.(*ast.CallExpr)
	if !ok || call.Ellipsis.IsValid() || len(call.Args) != 1 || types.ExprString(call.Fun) != callee {
		return nil
	}
	return call.Args[0]
}
