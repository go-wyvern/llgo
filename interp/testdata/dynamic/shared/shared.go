// Package shared is linked into the host, not the script.
package shared

import "reflect"

type Counter struct{ Value int }

var Current Counter
var Initialized int

func init() { Initialized++ }

//go:noinline
func Get() *Counter { return &Current }

//go:noinline
func (c *Counter) Add(delta int) int { c.Value += delta; return c.Value }

type Adder interface{ Add(int) int }

//go:noinline
func Clone(v any) any {
	x := reflect.ValueOf(v).Elem()
	if x.Type().Name() != "Local" || x.Field(0).Type() != reflect.TypeOf(Counter{}) {
		panic("foreign descriptor")
	}
	y := reflect.New(x.Type())
	y.Elem().Set(x)
	if y.Interface().(Adder).Add(2) != 42 {
		panic("promoted method")
	}
	return y.Interface()
}

//go:noinline
func IsCurrent(x any) bool { p, ok := x.(*Counter); return ok && p == &Current }

// Host registration and dispatch in different turns of the scheduler.
var pending func(int) int

func Subscribe(f func(int) int) { pending = f }
func Send(n int) int            { return pending(n) }
func Stop()                     { pending = nil }

//go:noinline
func Bytes(v any) bool {
	b, ok := v.([]byte)
	return ok && len(b) == 1 && b[0] == 42
}

//go:noinline
func Raise(v any) { panic(v) }

// Guard reports whether a callback finished normally. A panic must skip
// the assignment after call(), even when the callback ends in a tail call.
//
//go:noinline
func Guard(call func()) (value any, returned bool) {
	defer func() { value = recover() }()
	call()
	returned = true
	return
}
