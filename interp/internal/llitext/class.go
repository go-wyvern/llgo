package llitext

import (
	"encoding/json"
	"go/types"
	"maps"
	"slices"

	"golang.org/x/tools/go/ssa"
)

// Class describes the reflected portion of a script struct. The remainder
// lives in interpreter slots. Host-created instances use the same layout.
type Class struct {
	Name, Base string
	Words      int
	Fields     []Field
	Methods    []string
}

type Field struct {
	Name, PointerTo, Host string
	Anonymous             bool
	Slot                  int
}

func (c *compiler) classes() {
	var classes []Class
	for _, key := range slices.Sorted(maps.Keys(c.pkg.Members)) {
		decl, ok := c.pkg.Members[key].(*ssa.Type)
		if !ok {
			continue
		}
		t, ok := decl.Type().(*types.Named)
		if !ok || t.Obj().Pkg() != c.pkg.Pkg || t.Obj().Name() != key {
			continue
		}
		base := c.embedded(t)
		if base == nil {
			continue
		}
		d := Class{Name: key, Base: base.Obj().Pkg().Path() + "." + base.Obj().Name(), Words: c.words(t)}
		st := c.localStruct(t)
		for i := 1; i < st.NumFields(); i++ {
			f := st.Field(i)
			field := Field{Name: f.Name(), Anonymous: f.Embedded(), Slot: c.offset(st, i)}
			switch x := types.Unalias(f.Type()).(type) {
			case *types.Pointer:
				target, ok := types.Unalias(x.Elem()).(*types.Named)
				if !ok || c.embedded(target) == nil {
					continue
				}
				field.PointerTo = target.Obj().Name()
			case *types.Basic:
				if !directField(x) && x.Kind() != types.String {
					continue
				}
				field.Host = x.Name()
			case *types.Named:
				if _, ok := x.Underlying().(*types.Struct); !ok || x.Obj().Pkg() == nil || x.Obj().Pkg() == c.pkg.Pkg {
					continue
				}
				field.Host = x.Obj().Pkg().Path() + "." + x.Obj().Name()
			default:
				continue
			}
			d.Fields = append(d.Fields, field)
		}
		for i := 0; i < t.NumMethods(); i++ {
			m := t.Method(i)
			sig := m.Signature()
			if _, ok := sig.Recv().Type().(*types.Pointer); ok && m.Exported() && sig.Params().Len() == 0 && sig.Results().Len() == 0 {
				d.Methods = append(d.Methods, m.Name())
			}
		}
		classes = append(classes, d)
	}
	if len(classes) == 0 {
		return
	}
	data, err := json.Marshal(classes)
	if err != nil {
		c.fail("class metadata: %v", err)
	}
	h := c.temp("call i64 @llgo_string(ptr %s, i64 %d)", c.literal(string(data)), len(data))
	c.hostOp("llgo.classes", h)
}

// Aligned word-sized numeric fields can be addressed directly in the
// reflected object. They contain no Go pointers or write barriers.
func directField(t types.Type) bool {
	b, ok := types.Unalias(t).(*types.Basic)
	if !ok {
		return false
	}
	switch b.Kind() {
	case types.Int, types.Uint, types.Int64, types.Uint64, types.Float64:
		return true
	}
	return false
}
