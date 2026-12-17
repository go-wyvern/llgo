package hostwire

import (
	"reflect"
	"strings"
)

// Codec describes one registered package on either side of the Wasm bridge.
// Names refer to the public API, independent of the package's implementation.
// Only the owning run can convert between an opaque handle and a pointer.
type Codec struct {
	Types  map[string]reflect.Type
	Handle func(any) uint64
	Object func(reflect.Type, uint64) any
}

// Value preserves the declared type of a generated argument or result,
// including an interface whose current value is nil.
type Value struct {
	codec *Codec
	v     reflect.Value
}

func (c *Codec) Value(ptr any) Value {
	return Value{c, reflect.ValueOf(ptr).Elem()}
}

func (v Value) WriteToMessage(m *Message) {
	v.codec.Put(m, v.v)
}

func (v Value) ReadFromMessage(m *Message) {
	v.v.Set(v.codec.Get(m, v.v.Type()))
}

// Built-in wire types are also the conversion targets for named scalars.
var scalars = map[string]reflect.Type{
	"bool": reflect.TypeFor[bool](),
	"int":  reflect.TypeFor[int](), "uint": reflect.TypeFor[uint](),
	"int8": reflect.TypeFor[int8](), "uint8": reflect.TypeFor[uint8](),
	"int16": reflect.TypeFor[int16](), "uint16": reflect.TypeFor[uint16](),
	"int32": reflect.TypeFor[int32](), "uint32": reflect.TypeFor[uint32](),
	"int64": reflect.TypeFor[int64](), "uint64": reflect.TypeFor[uint64](),
	"float32": reflect.TypeFor[float32](), "float64": reflect.TypeFor[float64](),
	"string": reflect.TypeFor[string](),
}

// Only interface payloads carry tags. Include the underlying kind of a
// registered scalar so rebinding a name cannot silently change its width.
func (c *Codec) tag(t reflect.Type) string {
	if t.Kind() == reflect.Slice && t.Name() == "" && t.Elem().Kind() != reflect.Slice {
		return "[]" + c.tag(t.Elem())
	}
	if t == reflect.TypeFor[any]() {
		return "any"
	}
	kind := t.Kind().String()
	base := scalars[kind]
	if t == base {
		return kind
	}
	for name, typ := range c.Types {
		if t == typ {
			if base != nil {
				return name + "=" + kind
			}
			if t.Kind() == reflect.Pointer || t.Kind() == reflect.Interface {
				return name
			}
		}
	}
	panic("interp: unsupported host value " + t.String())
}

func (c *Codec) dynamicType(tag string) reflect.Type {
	name, slice := strings.CutPrefix(tag, "[]")
	t := scalars[name]
	if name == "any" {
		t = reflect.TypeFor[any]()
	} else if t == nil {
		key, _, _ := strings.Cut(name, "=")
		t = c.Types[key]
		if t == nil || t.Kind() == reflect.Slice || c.tag(t) != name {
			panic("interp: unknown host value type")
		}
	}
	if slice {
		return reflect.SliceOf(t)
	}
	if t.Kind() == reflect.Interface {
		panic("interp: expected a concrete host value")
	}
	return t
}

// Bound allocations even for sparse or cyclic []any values. Byte slices
// retain Message's separate size limit and fast path.
const (
	maxElements = 1 << 20
	maxDepth    = 32
)

func (c *Codec) Put(m *Message, v reflect.Value) {
	c.tag(v.Type())
	left := maxElements
	c.put(m, v, 0, &left)
}

func (c *Codec) put(m *Message, v reflect.Value, depth int, left *int) {
	if depth > maxDepth {
		panic("interp: host value nesting too deep")
	}
	t := v.Type()
	switch t.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			m.Put("")
		} else {
			v = v.Elem()
			m.Put(c.tag(v.Type()))
			c.put(m, v, depth+1, left)
		}
	case reflect.Pointer:
		var id uint64
		if !v.IsNil() {
			id = c.Handle(v.Interface())
			if id == 0 {
				panic("interp: invalid host object handle")
			}
		}
		m.Put(id)
	case reflect.Slice:
		if t == reflect.TypeFor[[]byte]() {
			m.Put(v.Interface())
		} else if v.IsNil() {
			m.Put(int32(-1))
		} else {
			if v.Len() > *left {
				panic("interp: too many host slice elements")
			}
			*left -= v.Len()
			m.Put(int32(v.Len()))
			for i := 0; i < v.Len(); i++ {
				c.put(m, v.Index(i), depth+1, left)
			}
		}
	default:
		if base := scalars[t.Kind().String()]; t != base {
			v = v.Convert(base)
		}
		m.Put(v.Interface())
	}
	if m.Len() > maxSize {
		panic("host call exceeds 16 MiB")
	}
}

func (c *Codec) Get(m *Message, t reflect.Type) reflect.Value {
	c.tag(t)
	left := maxElements
	return c.get(m, t, 0, &left)
}

func (c *Codec) get(m *Message, t reflect.Type, depth int, left *int) reflect.Value {
	if depth > maxDepth {
		panic("interp: host value nesting too deep")
	}
	switch t.Kind() {
	case reflect.Interface:
		var tag string
		m.Get(&tag)
		if tag == "" {
			return reflect.Zero(t)
		}
		concrete := c.dynamicType(tag)
		if !concrete.AssignableTo(t) {
			panic("interp: incompatible host interface value")
		}
		v := reflect.New(t).Elem()
		v.Set(c.get(m, concrete, depth+1, left))
		return v
	case reflect.Pointer:
		var id uint64
		m.Get(&id)
		if id == 0 {
			return reflect.Zero(t)
		}
		obj := reflect.ValueOf(c.Object(t, id))
		if !obj.IsValid() || obj.Type() != t || obj.IsNil() {
			panic("interp: invalid host object handle")
		}
		return obj
	case reflect.Slice:
		if t == reflect.TypeFor[[]byte]() {
			var b []byte
			m.Get(&b)
			return reflect.ValueOf(b)
		}
		var n int32
		m.Get(&n)
		if n == -1 {
			return reflect.Zero(t)
		}
		if n < 0 || int(n) > m.Len() || int(n) > *left {
			panic("interp: invalid host slice length")
		}
		*left -= int(n)
		v := reflect.MakeSlice(t, int(n), int(n))
		for i := 0; i < int(n); i++ {
			v.Index(i).Set(c.get(m, t.Elem(), depth+1, left))
		}
		return v
	default:
		base := scalars[t.Kind().String()]
		p := reflect.New(base)
		m.Get(p.Interface())
		if t != base {
			return p.Elem().Convert(t)
		}
		return p.Elem()
	}
}
