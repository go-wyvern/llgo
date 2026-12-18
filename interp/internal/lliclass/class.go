//go:build js && wasm && llgo

// Package lliclass constructs named script types using LLGo's Wasm ABI.
package lliclass

import (
	"fmt"
	"go/token"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/xgo-dev/llgo/runtime/abi"
)

// Class embeds a host struct at offset zero. Its additional exported pointer
// methods have no parameters or results.
type Class struct {
	Name    string
	Base    reflect.Type
	Fields  []Field
	Methods []string
}

// Field describes a direct field after the base. Set either Type or PointerTo.
// PointerTo names another class in the same group, including forward references.
type Field struct {
	Name      string
	Type      reflect.Type
	PointerTo string
	Anonymous bool
}

type descriptor struct {
	abi.StructType
	u abi.UncommonType
}
type receiver struct {
	typ  reflect.Type
	name string
}
type session struct {
	start    int
	entries  []receiver
	dispatch func(reflect.Value, string)
}

var (
	mu      sync.Mutex
	next    int
	current atomic.Pointer[session]
)

// Reset detaches this group. Old objects cannot enter a later group.
func Reset() {
	mu.Lock()
	current.Store(nil)
	mu.Unlock()
}

// Define returns the concrete struct types. Each callback receives an
// addressable pointer to an instance. No lock is held while calling dispatch.
func Define(specs []Class, dispatch func(obj reflect.Value, method string)) (out map[string]reflect.Type, err error) {
	mu.Lock()
	defer mu.Unlock()
	if current.Load() != nil {
		return nil, fmt.Errorf("lliclass: previous group still active")
	}
	defer func() {
		if v := recover(); v != nil {
			out = nil
			err = fmt.Errorf("lliclass: %v", v)
		}
	}()
	s := &session{start: next, dispatch: dispatch}
	out = make(map[string]reflect.Type, len(specs))
	descs := make(map[string]*descriptor, len(specs))
	for _, spec := range specs {
		if !token.IsIdentifier(spec.Name) || out[spec.Name] != nil || spec.Base == nil || spec.Base.Kind() != reflect.Struct || spec.Base.Name() == "" {
			return nil, fmt.Errorf("lliclass: invalid or duplicate class %q", spec.Name)
		}
		if len(spec.Methods) > 0 && dispatch == nil {
			return nil, fmt.Errorf("lliclass: missing dispatch")
		}
		first := next + len(s.entries)
		if first+len(spec.Methods) > len(thunks) {
			return nil, fmt.Errorf("lliclass: exhausted %d method slots in this Wasm instance", len(thunks))
		}
		d, t := build(spec, first)
		out[spec.Name] = t
		descs[spec.Name] = d
		for _, name := range spec.Methods {
			s.entries = append(s.entries, receiver{t, name})
		}
	}
	for _, spec := range specs {
		d := descs[spec.Name]
		for i, f := range spec.Fields {
			if f.PointerTo != "" {
				target := descs[f.PointerTo]
				if target == nil {
					return nil, fmt.Errorf("lliclass: unknown class %q", f.PointerTo)
				}
				d.Fields[i+1].Typ = target.PtrToThis_
			}
		}
	}
	next += len(s.entries)
	current.Store(s)
	return out, nil
}

func encoded(name string) *byte {
	return unsafe.StringData(abi.EncodeStructFieldName(name, "", token.IsExported(name), true))
}

// Compute the layout with ordinary fields to avoid StructOf's unsupported
// method promotion. Copy its metadata before changing field types or names.
func build(spec Class, first int) (*descriptor, reflect.Type) {
	fields := []reflect.StructField{{Name: spec.Base.Name(), Type: spec.Base}}
	for _, f := range spec.Fields {
		sf := reflect.StructField{Name: f.Name, Type: f.Type}
		if !token.IsExported(f.Name) {
			sf.PkgPath = "main"
		}
		if f.PointerTo != "" {
			if f.Type != nil {
				panic("ambiguous field type")
			}
			sf.Type = reflect.TypeFor[unsafe.Pointer]()
		}
		fields = append(fields, sf)
	}
	layout := reflect.StructOf(fields)
	src := abi.TypeOf(reflect.New(layout).Elem().Interface())
	d := new(descriptor)
	d.StructType = *(*abi.StructType)(unsafe.Pointer(src))
	d.Fields = append([]abi.StructField(nil), d.Fields...)
	d.Fields[0].Name_ = encoded(spec.Base.Name())
	for i, f := range spec.Fields {
		if f.Anonymous {
			d.Fields[i+1].Name_ = encoded(f.Name)
		}
	}
	d.TFlag |= abi.TFlagNamed | abi.TFlagUncommon
	d.Str_ = "main." + spec.Name
	d.u.PkgPath_ = "main"
	base := abi.TypeOf(reflect.New(spec.Base).Interface())
	var methods []abi.Method
	if u := base.Uncommon(); u != nil {
		methods = u.Methods()
	}
	for i, name := range spec.Methods {
		if !token.IsIdentifier(name) || !token.IsExported(name) {
			panic("expected exported method name")
		}
		m := thunks[first+i]()
		m.Name_ = name
		methods = append(methods, m)
	}
	// The ABI stores the exported prefix in lexical order.
	sort.Slice(methods, func(i, j int) bool {
		if methods[i].Exported() != methods[j].Exported() {
			return methods[i].Exported()
		}
		return methods[i].Name_ < methods[j].Name_
	})
	if len(methods) > 65535 {
		panic("too many methods")
	}
	// Follow reflect.StructOf's allocation pattern for the ABI's variable tail.
	storage := reflect.New(reflect.StructOf([]reflect.StructField{
		{Name: "P", Type: reflect.TypeFor[abi.PtrType]()},
		{Name: "U", Type: reflect.TypeFor[abi.UncommonType]()},
		{Name: "M", Type: reflect.ArrayOf(len(methods), reflect.TypeFor[abi.Method]())},
	})).Elem()
	p := (*abi.PtrType)(storage.Addr().UnsafePointer())
	*p = *(*abi.PtrType)(unsafe.Pointer(base))
	p.Elem = &d.Type
	p.TFlag = (p.TFlag &^ abi.TFlagExtraStar) | abi.TFlagUncommon
	p.Str_ = "*" + d.Str_
	p.PtrToThis_ = nil
	u := p.Uncommon()
	u.Moff = uint32(unsafe.Sizeof(*u))
	u.Mcount = uint16(len(methods))
	for i, m := range methods {
		if i > 0 && m.Name_ == methods[i-1].Name_ {
			panic("duplicate method " + m.Name_)
		}
		if m.Exported() {
			u.Xcount++
		}
		*u.Method(i) = m
	}
	d.PtrToThis_ = &p.Type
	var v any
	(*abi.EmptyInterface)(unsafe.Pointer(&v)).Type = &p.Type
	return d, reflect.TypeOf(v).Elem()
}
