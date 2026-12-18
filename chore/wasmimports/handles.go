package main

import (
	"fmt"
	"go/token"
	"go/types"
)

// handleTypes limits recursive decoding on WebAssembly stacks. Export named
// dependencies in postorder, so most child declarations are complete before
// their parents are read. The zip reader shares their identity across entries.
func handleTypes(roots []*types.Package) *types.Package {
	seed := types.NewPackage("internal/llgo/wasmimports", "wasmimports")
	visited := make(map[types.Type]bool)
	var walk func(types.Type)
	walk = func(t types.Type) {
		if visited[t] {
			return
		}
		visited[t] = true
		switch v := t.(type) {
		case *types.Alias:
			walk(v.Rhs())
		case *types.Pointer:
			walk(v.Elem())
		case *types.Slice:
			walk(v.Elem())
		case *types.Array:
			walk(v.Elem())
		case *types.Chan:
			walk(v.Elem())
		case *types.Map:
			walk(v.Key())
			walk(v.Elem())
		case *types.Tuple:
			for i := 0; i < v.Len(); i++ {
				walk(v.At(i).Type())
			}
		case *types.Signature:
			walk(v.Params())
			walk(v.Results())
		case *types.Struct:
			for i := 0; i < v.NumFields(); i++ {
				walk(v.Field(i).Type())
			}
		case *types.Interface:
			for i := 0; i < v.NumEmbeddeds(); i++ {
				walk(v.EmbeddedType(i))
			}
			for i := 0; i < v.NumExplicitMethods(); i++ {
				walk(v.ExplicitMethod(i).Type())
			}
		case *types.Named:
			if v.TypeArgs().Len() != 0 || v.TypeParams().Len() != 0 || v.Obj().Pkg() == nil {
				return
			}
			if s, ok := v.Underlying().(*types.Struct); ok {
				v.SetUnderlying(opaqueStruct(s))
			}
			walk(v.Underlying())
			for i := 0; i < v.NumMethods(); i++ {
				walk(v.Method(i).Type())
			}
			name := fmt.Sprintf("T%08d", seed.Scope().Len())
			seed.Scope().Insert(types.NewVar(token.NoPos, seed, name, types.NewPointer(v)))
		}
	}
	for _, pkg := range roots {
		for _, name := range pkg.Scope().Names() {
			obj := pkg.Scope().Lookup(name)
			if obj.Exported() {
				walk(obj.Type())
			}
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
