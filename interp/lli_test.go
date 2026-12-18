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

func TestLLIReentrantCallback(t *testing.T) {
	var s lliSession
	var cb func(int) int
	s.callback = func(name string, w *[6]uint64) (uint64, error) {
		if s.close() {
			t.Fatal("closed a busy module")
		}
		if name != "inc" || w[0] != 40 {
			t.Fatalf("bad captures: %s %v", name, w)
		}
		if w[4] == 2 {
			return uint64(cb(1) + 1), nil
		}
		return w[0] + w[4], nil
	}
	cb = s.makeCallback(reflect.TypeOf(cb), lliClosure{"inc", [4]uint64{40}}).Interface().(func(int) int)
	if got := cb(2); got != 42 || s.err != nil {
		t.Fatalf("%d, %v", got, s.err)
	}
	if !s.close() || !s.close() || cb(2) != 0 {
		t.Fatal("late callback entered closed module")
	}
}

func TestLLIDrain(t *testing.T) {
	var s lliSession
	var n int
	s.dispose = func() { n++ }
	s.enter()
	s.enter()
	s.drain.Store(true)
	s.leave()
	if s.enter() || n != 0 {
		t.Fatal("unexpected admission or disposal while draining")
	}
	s.leave()
	if n != 1 || !s.close() || n != 1 {
		t.Fatal("expected exactly one disposal")
	}
}

func TestLLIHostRecover(t *testing.T) {
	var s lliSession
	token := new(int)
	proc, raise := t.Name()+".Try", t.Name()+".Stop"
	RegisterLLIFunc(raise, func() { panic(token) })
	RegisterLLIFunc(proc, func(fn func()) (handled bool) {
		defer func() { handled = recover() == token }()
		fn()
		return false
	})
	defer lliFunctions.Delete(raise)
	defer lliFunctions.Delete(proc)
	s.callback = func(_ string, _ *[6]uint64) (uint64, error) {
		return s.invoke(raise, 0, [4]uint64{}), nil
	}
	s.enter()
	defer s.leave()
	h := s.hold(reflect.ValueOf(lliClosure{name: "handler"}))
	if got := s.invoke(proc, 0, [4]uint64{h}); got != 1 || s.err != nil {
		t.Fatalf("panic was lost across a nested callback: %d, %v", got, s.err)
	}
}
