package main

import (
	"fmt"
	"go/token"
	"go/types"
)

// handleTypes limits recursive decoding on WebAssembly stacks. Decode
// dependencies before their users, including dependencies of cyclic types.
func handleTypes(roots []*types.Package, opaque bool) *types.Package {
	seed := types.NewPackage("internal/llgo/wasmimports", "wasmimports")
	var pending []*types.Named
	deps := map[*types.Named][]*types.Named{}
	var walk func(*types.Named, types.Type)
	walk = func(owner *types.Named, t types.Type) {
		switch v := t.(type) {
		case *types.Alias:
			walk(owner, v.Rhs())
		case *types.Pointer:
			walk(owner, v.Elem())
		case *types.Slice:
			walk(owner, v.Elem())
		case *types.Array:
			walk(owner, v.Elem())
		case *types.Chan:
			walk(owner, v.Elem())
		case *types.Map:
			walk(owner, v.Key())
			walk(owner, v.Elem())
		case *types.Tuple:
			for i := 0; i < v.Len(); i++ {
				walk(owner, v.At(i).Type())
			}
		case *types.Signature:
			walk(owner, v.Params())
			walk(owner, v.Results())
		case *types.Struct:
			for i := 0; i < v.NumFields(); i++ {
				walk(owner, v.Field(i).Type())
			}
		case *types.Interface:
			for i := 0; i < v.NumEmbeddeds(); i++ {
				walk(owner, v.EmbeddedType(i))
			}
			for i := 0; i < v.NumExplicitMethods(); i++ {
				walk(owner, v.ExplicitMethod(i).Type())
			}
		case *types.Named:
			if v.Obj().Pkg() == nil {
				return
			}
			if v.TypeArgs().Len() != 0 {
				for i := 0; i < v.TypeArgs().Len(); i++ {
					walk(owner, v.TypeArgs().At(i))
				}
				v = v.Origin()
			}
			if opaque && v.TypeParams().Len() != 0 {
				return
			}
			if owner != nil && owner != v {
				deps[owner] = append(deps[owner], v)
			}
			if _, ok := deps[v]; ok {
				return
			}
			deps[v] = nil
			if s, ok := v.Underlying().(*types.Struct); ok && opaque {
				v.SetUnderlying(opaqueStruct(s))
			}
			walk(v, v.Underlying())
			for i := 0; i < v.NumMethods(); i++ {
				walk(v, v.Method(i).Type())
			}
			pending = append(pending, v)
		}
	}
	for _, pkg := range roots {
		for _, name := range pkg.Scope().Names() {
			obj := pkg.Scope().Lookup(name)
			if obj.Exported() {
				walk(nil, obj.Type())
			}
		}
	}
	emit := func(v *types.Named) {
		name := fmt.Sprintf("T%08d", seed.Scope().Len())
		seed.Scope().Insert(types.NewVar(token.NoPos, seed, name, v))
		delete(deps, v)
	}
	for len(pending) > 0 {
		n := len(pending)
		next := pending[:0]
		for _, v := range pending {
			ready := true
			for _, dep := range deps[v] {
				if _, ok := deps[dep]; ok {
					ready = false
					break
				}
			}
			if ready {
				emit(v)
			} else {
				next = append(next, v)
			}
		}
		pending = next
		// A cycle prevents further topological progress. Start with the
		// smallest remaining dependency graph, preferring shallower walks.
		// Emitting one member breaks the cycle for the next iteration.
		if len(pending) == n {
			chosen := 0
			best, smallest := n+1, n+1
			for j, v := range pending {
				seen := map[*types.Named]bool{}
				height := 0
				var reach func(*types.Named, int)
				reach = func(x *types.Named, level int) {
					if seen[x] {
						return
					}
					seen[x] = true
					height = max(height, level)
					for _, w := range deps[x] {
						if _, ok := deps[w]; ok {
							reach(w, level+1)
						}
					}
				}
				reach(v, 1)
				if len(seen) < smallest || len(seen) == smallest && height < best {
					chosen = j
					smallest, best = len(seen), height
				}
			}
			emit(pending[chosen])
			pending = append(pending[:chosen], pending[chosen+1:]...)
		}
	}
	seed.MarkComplete()
	return seed
}

// Opaque host structs stay in Go. Preserve field indices, tags, comparison
// constraints and promotion through embeddings. The private representation
// cannot be used for unsafe.Sizeof or conversions against the original layout.
func opaqueStruct(s *types.Struct) *types.Struct {
	fields := make([]*types.Var, s.NumFields())
	tags := make([]string, s.NumFields())
	for i := range fields {
		f := s.Field(i)
		if !f.Exported() && !f.Embedded() {
			var marker types.Type = types.Typ[types.Uint8]
			if !types.Comparable(f.Type()) {
				marker = types.NewSlice(marker)
			}
			f = types.NewField(f.Pos(), f.Pkg(), f.Name(), marker, false)
		}
		fields[i] = f
		tags[i] = s.Tag(i)
	}
	return types.NewStruct(fields, tags)
}
