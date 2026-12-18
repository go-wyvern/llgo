//go:build (cgo && !ios && !llgo && (darwin || linux || windows)) || (llgo && js && wasm && llgo.lli && llgo.wasmcompiler)

package interp

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	llssa "github.com/xgo-dev/llgo/ssa"
)

// A snapshot belongs to one checked main package. Its first digest covers
// every declaration, signature, and non-editable body. Following digests
// cover editable bodies in source order. Keep the worker boundary small:
// no ASTs, types or pointers survive compilation.
type functionPlan struct {
	key   string
	names []string
	decls []*ast.FuncDecl
}

func planFunctions(pkg *Package, checked *CheckedPackage, archive string) *functionPlan {
	if archive == "" || len(checked.Syntax) != 1 {
		return nil
	}
	src, file := pkg.source, checked.Syntax[0]
	// XGo emits line directives between statements. Ignore only actual
	// position directives, never similar text in raw strings or pragmas.
	offset := func(pos token.Pos) int { return checked.Fset.PositionFor(pos, false).Offset }
	var lines [][2]int
	for _, group := range file.Comments {
		for _, c := range group.List {
			if strings.HasPrefix(c.Text, "//line ") && checked.Fset.PositionFor(c.Pos(), false).Column == 1 {
				lines = append(lines, [2]int{offset(c.Pos()), offset(c.End())})
			} else if strings.HasPrefix(c.Text, "//go:") || strings.HasPrefix(c.Text, "//llgo:") {
				return nil
			}
		}
	}
	var plan functionPlan
	var header, bodies []byte
	start := 0
	take := func(end int) []byte {
		var data []byte
		for len(lines) > 0 && lines[0][0] < end {
			data = append(data, src[start:lines[0][0]]...)
			start = lines[0][1]
			lines = lines[1:]
		}
		data = append(data, src[start:end]...)
		start = end
		return data
	}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil || fn.Name.Name == "_" || fn.Recv == nil && fn.Name.Name == "init" {
			continue
		}
		obj, ok := checked.TypesInfo.Defs[fn.Name].(*types.Func)
		if !ok || obj.Signature().TypeParams().Len() != 0 || obj.Signature().RecvTypeParams().Len() != 0 {
			return nil
		}
		name := llssa.FuncName(checked.Types, fn.Name.Name, obj.Signature().Recv(), false)
		plan.names = append(plan.names, name)
		plan.decls = append(plan.decls, fn)
		header = append(header, take(offset(fn.Body.Pos()))...)
		header = append(header, 0)
		body := sha256.Sum256(take(offset(fn.Body.End())))
		bodies = append(bodies, body[:]...)
	}
	if len(plan.names) == 0 {
		return nil
	}
	header = append(header, take(len(src))...)
	// A body can introduce a transitive dependency on another package
	// variable. Keep main.init only when go/types still orders its
	// initializers the same way. Use declaration order, not byte offsets
	// (an edit may shift every later declaration).
	if order := checked.TypesInfo.InitOrder; len(order) > 1 {
		ordinals := make(map[ast.Expr]uint64)
		for _, decl := range file.Decls {
			if d, ok := decl.(*ast.GenDecl); ok && d.Tok == token.VAR {
				for _, spec := range d.Specs {
					for _, expr := range spec.(*ast.ValueSpec).Values {
						ordinals[expr] = uint64(len(ordinals))
					}
				}
			}
		}
		header = append(header, 0)
		for _, init := range order {
			id, ok := ordinals[init.Rhs]
			if !ok {
				return nil
			}
			header = binary.AppendUvarint(header, id)
		}
	}
	layout := sha256.Sum256(header)
	plan.key = archive + "\x00" + pkg.filename + "\x00" + hex.EncodeToString(layout[:]) + hex.EncodeToString(bodies)
	return &plan
}

// Compare equal-sized body hashes only after the ABI and file identity
// match. The live host, compiler identity and options are checked in JS.
func (plan *functionPlan) selectBodies(previous string) (map[string]bool, bool) {
	const width = sha256.Size * 2
	start := len(plan.key) - len(plan.names)*width
	update := len(previous) == len(plan.key) && previous[:start] == plan.key[:start]
	selected := make(map[string]bool)
	for i, n := range plan.names {
		at := start + i*width
		if !update || previous[at:at+width] != plan.key[at:at+width] {
			selected[n] = true
		}
	}
	return selected, update
}

// Hide the other definitions only after successful type checking. Their
// signatures are still available to SSA as external declarations.
func (plan *functionPlan) restrict(selected map[string]bool) {
	for i, n := range plan.names {
		if !selected[n] {
			plan.decls[i].Body = nil
		}
	}
}
