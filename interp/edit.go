//go:build (cgo && !ios && !llgo && (darwin || linux || windows)) || (llgo && js && wasm && llgo.lli && llgo.wasmcompiler)

package interp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"math"
	"slices"
	"strconv"
	"sync"
)

// editPlan factors a checked source file into a source template and typed
// numeric data. Only rewrite ordinary value contexts. Do not move constants
// out of arithmetic, array bounds, conversions, variadic lists or switches.
type editPlan struct {
	template []byte
	values   [2][]uint64
}

var editNames = [...]string{"__llgo_edit_i", "__llgo_edit_f"}
var editSymbols = [...]string{"main.$llgo.edit.i", "main.$llgo.edit.f"}

func planEdits(src []byte, checked *CheckedPackage) *editPlan {
	if bytes.Contains(src, []byte("__llgo_edit_")) || bytes.Contains(src, []byte("$llgo.edit.")) {
		return nil
	}
	for _, name := range []string{"int", "float64"} {
		if checked.Types.Scope().Lookup(name) != nil || checked.TypesInfo.Scopes[checked.Syntax[0]].Lookup(name) != nil {
			return nil
		}
	}
	type site struct {
		offset, end, kind int
		bits              uint64
	}
	var sites []site
	collect := func(e ast.Expr) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || (lit.Kind != token.INT && lit.Kind != token.FLOAT) {
			return
		}
		tv := checked.TypesInfo.Types[e]
		if tv.Value == nil {
			return
		}
		start := checked.Fset.PositionFor(e.Pos(), false).Offset
		s := site{offset: start, end: start + len(lit.Value)}
		switch tv.Type {
		case types.Typ[types.Int]:
			v, valid := constant.Int64Val(constant.ToInt(tv.Value))
			if !valid {
				return
			}
			s.bits = uint64(v)
		case types.Typ[types.Float64]:
			v, _ := constant.Float64Val(tv.Value)
			s.kind, s.bits = 1, math.Float64bits(v)
		default:
			return
		}
		sites = append(sites, s)
	}
	ast.Inspect(checked.Syntax[0], func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.AssignStmt:
			if n.Tok == token.ASSIGN || n.Tok == token.DEFINE {
				for _, rhs := range n.Rhs {
					collect(rhs)
				}
			}
		case *ast.CallExpr:
			sig, _ := checked.TypesInfo.TypeOf(n.Fun).(*types.Signature)
			if sig == nil || sig.Variadic() || sig.Params().Len() != len(n.Args) || checked.TypesInfo.Types[n.Fun].IsBuiltin() {
				break
			}
			for i, arg := range n.Args {
				switch sig.Params().At(i).Type() {
				case types.Typ[types.Int], types.Typ[types.Float64]:
					collect(arg)
				}
			}
		}
		return true
	})
	if len(sites) == 0 || len(sites) > 4096 {
		return nil
	}
	// A nested call can precede another literal in its parent call.
	slices.SortFunc(sites, func(a, b site) int { return a.offset - b.offset })
	plan := new(editPlan)
	var buf bytes.Buffer
	offset := 0
	for _, s := range sites {
		buf.Write(src[offset:s.offset])
		offset = s.end
		buf.WriteString(editNames[s.kind] + "[" + strconv.Itoa(len(plan.values[s.kind])) + "]")
		plan.values[s.kind] = append(plan.values[s.kind], s.bits)
	}
	buf.Write(src[offset:])
	for k, vs := range plan.values {
		if len(vs) == 0 {
			continue
		}
		// An extra nonzero word gives all-zero tables a real data segment.
		ty := [...]string{"int", "float64"}[k]
		buf.WriteString("\nvar " + editNames[k] + " [" + strconv.Itoa(1+len(vs)) + "]" + ty + "\n")
	}
	plan.template = buf.Bytes()
	return plan
}

// A compiler may load its imports dynamically, even if the worker code
// stays identical. Match both the original bytes and the set of unmodified
// host package references. A custom or extended import map gets a full build.
type editArchive struct {
	sync.Mutex
	roots  Imports
	digest string
}

func (a *editArchive) remember(m Imports, data []byte) {
	hash := sha256.Sum256(data)
	a.Lock()
	defer a.Unlock()
	a.roots = maps.Clone(m)
	a.digest = hex.EncodeToString(hash[:])
}

func (a *editArchive) key(m Imports) string {
	a.Lock()
	defer a.Unlock()
	if !maps.Equal(m, a.roots) {
		return ""
	}
	return a.digest
}
