//go:build (cgo && !ios && !llgo && (darwin || linux || windows)) || (llgo && js && wasm && llgo.lli && llgo.wasmcompiler)

package interp

import (
	"fmt"
	"math"

	"github.com/xgo-dev/llvm"
)

// The private Go globals have no initializer in the syntax. Assign them
// initialized, mutable storage after lowering. External linkage prevents
// constant folding, hidden visibility binds all reads to this module.
func (p *editPlan) materialize(m llvm.Module) error {
	for k, values := range p.values {
		if len(values) == 0 {
			continue
		}
		g := m.NamedGlobal("main." + editNames[k])
		if g.IsNil() || g.Initializer().IsNil() || !g.Initializer().IsNull() || !m.NamedGlobal(editSymbols[k]).IsNil() {
			return fmt.Errorf("interp: unexpected edit table %s", editNames[k])
		}
		ty := g.GlobalValueType()
		if ty.TypeKind() != llvm.ArrayTypeKind || ty.ArrayLength() != len(values)+1 {
			return fmt.Errorf("interp: unexpected edit table layout")
		}
		elem := ty.ElementType()
		words := make([]llvm.Value, len(values)+1)
		if k == 0 && elem == m.Context().Int64Type() {
			for i, bits := range values {
				words[i] = llvm.ConstInt(elem, bits, false)
			}
			words[len(values)] = llvm.ConstInt(elem, uint64(len(values)), false)
		} else if k == 1 && elem == m.Context().DoubleType() {
			for i, bits := range values {
				words[i] = llvm.ConstFloat(elem, math.Float64frombits(bits))
			}
			words[len(values)] = llvm.ConstFloat(elem, float64(len(values)))
		} else {
			return fmt.Errorf("interp: unexpected edit table element")
		}
		g.SetName(editSymbols[k])
		g.SetInitializer(llvm.ConstArray(elem, words))
		g.SetLinkage(llvm.ExternalLinkage)
		g.SetVisibility(llvm.HiddenVisibility)
	}
	return nil
}
