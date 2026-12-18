package interp

import (
	"reflect"
	"runtime"
	"testing"
)

func TestLLIVariadic(t *testing.T) {
	var s lliSession
	name := t.Name() + ".Variadic"
	var got []any
	RegisterLLIFunc(name, func(label string, args ...any) { got = append([]any{label}, args...) })
	defer lliFunctions.Delete(name)
	p := s.invoke("llgo.alloc", 0, [4]uint64{2})
	runtime.GC()
	slots := s.slots[p]
	slots[0] = s.invoke("llgo.box.int", 0, [4]uint64{42})
	slots[1] = s.encode(reflect.ValueOf("string"))
	vector := s.invoke("llgo.slice", 0, [4]uint64{p, 2})
	s.invoke(name, 0, [4]uint64{s.encode(reflect.ValueOf("values")), vector})
	if s.err != nil || !reflect.DeepEqual(got, []any{"values", 42, "string"}) {
		t.Fatalf("%v, %v", s.err, got)
	}
	s.invoke("llgo.slice", 0, [4]uint64{p + 1, 2})
	if s.err == nil {
		t.Fatal("accepted unregistered vector address")
	}
	if !s.close() || s.slots != nil {
		t.Fatal("slot storage left after close")
	}
}

func TestLLIHandlePages(t *testing.T) {
	var s lliSession
	text := s.literal("hello")
	number := s.box("int", 42)
	cb := lliClosure{"run", [4]uint64{number}}
	callback := s.closure(cb)
	for i := 0; i < 3*lliPageSize; i++ {
		id := s.hold(reflect.ValueOf(i))
		if id != uint64(i)+4 {
			t.Fatalf("unexpected handle %d", id)
		}
	}
	runtime.GC()
	for i := 0; i < 3*lliPageSize; i++ {
		if got := s.object(uint64(i) + 4).Int(); got != int64(i) {
			t.Fatalf("incorrect value %d at %d", got, i)
		}
	}
	if s.literal("hello") != text || s.box("int", 42) != number || s.closure(cb) != callback || s.box("int64", 42) == number {
		t.Fatal("lost typed handles")
	}
	if !s.close() || s.count != 0 || s.objects != nil || s.strings != nil || s.closures != nil || s.scalars != nil {
		t.Fatal("retained session data")
	}
}
