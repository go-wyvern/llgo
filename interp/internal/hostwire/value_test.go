package hostwire

import (
	"math"
	"reflect"
	"testing"
)

type display interface{ Name() string }
type actor struct{ label string }

func (a *actor) Name() string { return a.label }

func TestValueRoundTrip(t *testing.T) {
	type key int64
	type label string
	type flag bool
	type count uint
	a := &actor{"a"}
	c := Codec{
		Types: map[string]reflect.Type{
			"*Actor":  reflect.TypeOf(a),
			"Display": reflect.TypeFor[display](),
			"Key":     reflect.TypeFor[key](),
			"Label":   reflect.TypeFor[label](),
			"Flag":    reflect.TypeFor[flag](),
			"Count":   reflect.TypeFor[count](),
		},
		Handle: func(obj any) uint64 {
			if obj != a {
				t.Fatal("unexpected handle", obj)
			}
			return 2
		},
		Object: func(typ reflect.Type, id uint64) any {
			if typ != reflect.TypeOf(a) || id != 2 {
				t.Fatal("unexpected object", typ, id)
			}
			return a
		},
	}
	payload := []any{
		nil, true, int(-3), int8(-4), int16(-5), int32(-6), int64(math.MinInt64),
		^uint(0), uint8(1), uint16(2), uint32(3), uint64(math.MaxUint64),
		float32(1.25), math.Inf(1), "a\x00b", []byte(nil), []byte{}, []byte{255},
		flag(true), count(^uint(0)), label("label"), key(9007199254740993),
		[]key{-1, 2}, []string{}, []int(nil), []any{nil, []any{key(3), a}},
		[]*actor{a, nil}, []display{a, nil, (*actor)(nil)}, (*actor)(nil),
	}
	var m Message
	var d display = a
	c.Value(&payload).WriteToMessage(&m)
	c.Value(&d).WriteToMessage(&m)
	var got []any
	var out display
	c.Value(&got).ReadFromMessage(&m)
	c.Value(&out).ReadFromMessage(&m)
	if !reflect.DeepEqual(got, payload) || m.Len() != 0 {
		t.Fatalf("got %#v, trailing %d", got, m.Len())
	}
	if out != a || out.Name() != "a" {
		t.Fatalf("lost object identity: %v", out)
	}
}

func TestValueRebind(t *testing.T) {
	type from int64
	type to int64
	src := Codec{Types: map[string]reflect.Type{"Key": reflect.TypeFor[from]()}}
	dst := Codec{Types: map[string]reflect.Type{"Key": reflect.TypeFor[to]()}}
	var in any = []from{42, -4}
	var out any
	var m Message
	src.Value(&in).WriteToMessage(&m)
	dst.Value(&out).ReadFromMessage(&m)
	if !reflect.DeepEqual(out, []to{42, -4}) {
		t.Fatalf("got %#v", out)
	}
	type wrong int32
	dst.Types["Key"] = reflect.TypeFor[wrong]()
	src.Value(&in).WriteToMessage(&m)
	mustPanic(t, "interp: unknown host value type", func() { dst.Value(&out).ReadFromMessage(&m) })
}

func TestValueRejectsInvalidPayloads(t *testing.T) {
	c := Codec{Types: map[string]reflect.Type{"Display": reflect.TypeFor[display]()}}
	var m Message
	m.Put("int")
	mustPanic(t, "interp: incompatible host interface value", func() { c.Get(&m, reflect.TypeFor[display]()) })
	m.Put("Display")
	mustPanic(t, "interp: expected a concrete host value", func() { c.Get(&m, reflect.TypeFor[any]()) })
	m.Put("[]*Unknown")
	mustPanic(t, "interp: unknown host value type", func() { c.Get(&m, reflect.TypeFor[any]()) })
	for _, n := range []int32{-2, 1, math.MaxInt32} {
		m.Put(n)
		mustPanic(t, "interp: invalid host slice length", func() { c.Get(&m, reflect.TypeFor[[]string]()) })
	}
	var v any = map[string]int{"a": 1}
	mustPanic(t, "interp: unsupported host value map[string]int", func() { c.Value(&v).WriteToMessage(&m) })
	cycle := make([]any, 1)
	cycle[0] = cycle
	mustPanic(t, "interp: host value nesting too deep", func() { c.Put(&m, reflect.ValueOf(cycle)) })
	m.Reset()
	for i := 0; i <= maxDepth; i++ {
		m.Put(int32(1))
		m.Put("[]any")
	}
	m.Put(int32(0))
	mustPanic(t, "interp: host value nesting too deep", func() { c.Get(&m, reflect.TypeFor[[]any]()) })
}
