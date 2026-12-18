package interp

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

type lliCounter int

func (c *lliCounter) Add(delta int) int { *c += lliCounter(delta); return int(*c) }
func (c *lliCounter) Fail()             { panic("host failed") }

func TestLLIHandles(t *testing.T) {
	var s lliSession
	name := t.Name() + ".New"
	RegisterLLIFunc(name, func(n int) *lliCounter { v := lliCounter(n); return &v })
	defer lliFunctions.Delete(name)
	id := s.invoke(name, 0, [4]uint64{40})
	if got := s.invoke("Add", id, [4]uint64{2}); s.err != nil || got != 42 {
		t.Fatalf("%v, %v", got, s.err)
	}
	for _, x := range []any{42, int64(-9), true, "text", math.Pi} {
		v := reflect.ValueOf(x)
		if got := s.decode(v.Type(), s.encode(v)).Interface(); got != x {
			t.Errorf("%v became %v", x, got)
		}
	}
	s.invoke("Fail", id, [4]uint64{})
	if s.err == nil || !strings.Contains(s.err.Error(), "host failed") {
		t.Fatalf("host panic: %v", s.err)
	}
	for _, i := range []uint64{0, id + 1} {
		var other lliSession
		if got := other.invoke("NoSuchMethod", i, [4]uint64{}); got != 0 || other.err == nil {
			t.Errorf("unexpected lookup of %d", i)
		}
	}
}
