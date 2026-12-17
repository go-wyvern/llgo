//go:build (darwin && arm64 && cgo && !ios && !llgo) || (js && wasm)

package interp

import (
	"reflect"
	"strings"
	"testing"

	"github.com/xgo-dev/llgo/interp/internal/hostwire"
)

func TestBrowserObjectHandles(t *testing.T) {
	type other struct{ n int }
	a := new(hostActor)
	c := NewContext()
	if err := c.RegisterPackage(HostPackage{
		Path: "world", Name: "world",
		Objects: map[string]HostObject{
			"Actor": {Type: reflect.TypeOf(a), Methods: map[string]any{"Move": func(p *hostActor) { p.n++ }}},
			"Other": {Type: reflect.TypeFor[*other]()},
		},
	}); err != nil {
		t.Fatal(err)
	}
	move := func(run *browserRun, id uint64) error {
		m := new(hostwire.Message)
		m.Put("world")
		m.Put("Actor.Move")
		m.Put("func(*Actor)")
		m.Put(id)
		_, err := c.hosts.invoke(m, nil, run)
		return err
	}
	run := newBrowserRun()
	for i, v := range []any{(*hostActor)(nil), a, a, new(other)} {
		m := new(hostwire.Message)
		run.put(m, reflect.ValueOf(v), nil)
		var id uint64
		m.Get(&id)
		if want := []uint64{0, 1, 1, 2}[i]; id != want {
			t.Fatalf("id = %d, want %d", id, want)
		}
	}
	if err := move(run, 1); err != nil || a.n != 1 {
		t.Fatalf("Move: %v, n=%d", err, a.n)
	}
	for _, err := range []error{move(run, 2), move(run, 3), move(newBrowserRun(), 1)} {
		if err == nil || !strings.Contains(err.Error(), "invalid host object") {
			t.Fatalf("wrong or missing handle: %v", err)
		}
	}
}

func TestBrowserCleanup(t *testing.T) {
	run := newBrowserRun()
	var calls int
	scope := &callbackScope{run: run, callback: func(*hostwire.Message) (*hostwire.Message, error) {
		t.Fatal("stale event reached the guest")
		return nil, nil
	}}
	tick := scope.bind(0, reflect.TypeFor[func() int](), true).Interface().(func() int)
	run.subscribe(scope, func() { calls++; panic("cleanup error") })
	run.subscribe(nil, func() { calls++; tick() })
	if err := run.close(); err == nil || !strings.Contains(err.Error(), "cleanup error") {
		t.Fatalf("close: %v", err)
	}
	if got := tick(); got != 0 || calls != 2 || scope.run != nil || scope.callback != nil || len(run.events) != 0 {
		t.Fatalf("tick=%d cleanup calls=%d pending=%d", got, calls, len(run.events))
	}
	// A reentrant cancellation can finish before registration returns.
	run.subscribe(nil, func() { calls++ })
	if calls != 3 || len(run.events) != 0 {
		t.Fatal("leaked late subscription")
	}
}

func TestAwaitFirstCompletion(t *testing.T) {
	run := newBrowserRun()
	c := NewContext()
	err := c.RegisterPackage(HostPackage{Path: "clock", Name: "clock", Funcs: map[string]any{
		"Wait": Await(func(resume func(any)) func() {
			resume(1)
			resume(map[string]int{}) // an unsupported value must be ignored
			return nil
		}),
	}})
	if err != nil {
		t.Fatal(err)
	}
	m := new(hostwire.Message)
	m.Put("clock")
	m.Put("Wait")
	m.Put(c.hosts["clock"].calls["Wait"].signature)
	m.Put(true)
	n := 0
	_, err = c.hosts.invoke(m, func(call *hostwire.Message) (*hostwire.Message, error) {
		n++
		return new(hostwire.Message), nil
	}, run)
	if err != nil || run.close() != nil || n != 1 {
		t.Fatalf("completions=%d, call=%v, run=%v", n, err, run.err)
	}
}
