// Exercise a single saved guest across independent browser event loops.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp"
)

type key int64
type mover interface{ Move(int) int }
type actor struct{ x int }

func (a *actor) Move(dx int) int {
	a.x += dx
	return a.x
}

// A new JS task can run only once the previous callback yielded the browser.
func nextFrame(f func()) {
	var cb js.Func
	cb = js.FuncOf(func(js.Value, []js.Value) any {
		defer cb.Release()
		f()
		return nil
	})
	if js.Global().Get("requestAnimationFrame").Type() == js.TypeFunction {
		js.Global().Call("requestAnimationFrame", cb)
	} else {
		js.Global().Call("setTimeout", cb, 0)
	}
}

func main() {
	data := js.Global().Get("gameIR")
	ir := make([]byte, data.Length())
	js.CopyBytesToGo(ir, data)
	for _, mode := range []string{"play", "parallel", "cancel", "panic", "sync", "play"} {
		run(ir, mode)
	}
	js.Global().Set("result", "success")
}

func run(ir []byte, mode string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := interp.NewContext()
	var out bytes.Buffer
	c.RunContext, c.Stdout, c.Stderr = ctx, &out, &out

	a := new(actor)
	var ready func() bool
	var pending func(float64)
	var waits, stops, removals int
	onKeys := func(_ *actor, predicate func() bool, press func(key, []key, mover, any)) func() {
		ready = predicate
		nextFrame(func() {
			if mode == "sync" {
				ready()
				return
			}
			if !ready() {
				panic("predicate must be synchronous")
			}
			const k key = 9007199254740993
			keys := []key{k, 3}
			press(k, keys, a, k)
			if mode == "parallel" {
				press(k, keys, a, k)
			}
			keys[1] = 99
		})
		return func() { removals++ }
	}
	wait := func(resume func(float64)) func() {
		pending = resume
		waits++
		frame := waits
		nextFrame(func() {
			want := frame
			if mode == "parallel" {
				want++
			}
			if ready() || a.x != want {
				panic("handler did not park")
			}
			if mode == "cancel" {
				cancel()
				return
			}
			resume(float64(frame) / 4)
			resume(-1) // a duplicate must not wake the next wait
		})
		return func() { stops++ }
	}
	if err := c.RegisterPackage(interp.HostPackage{
		Path: "example.org/engine/v4", Name: "engine",
		Types: map[string]reflect.Type{"Key": reflect.TypeFor[key](), "Mover": reflect.TypeFor[mover]()},
		Funcs: map[string]any{
			"Echo": func(m mover, vs ...any) (mover, []any) {
				if m != a || len(vs) != 7 || vs[0] != key(42) || vs[4] != a || vs[5] != (*actor)(nil) {
					panic("host values")
				}
				return m, vs
			},
			"Now":           interp.Await(func(k key, f func(key, string)) func() { f(k+1, "now"); f(0, "duplicate"); return nil }),
			"Mode":          func() string { return mode },
			"Current":       func() *actor { return a },
			"WaitNextFrame": interp.Await(wait),
		},
		Objects: map[string]interp.HostObject{
			"Actor": {Type: reflect.TypeFor[*actor](), Methods: map[string]any{
				"Move":   (*actor).Move,
				"OnKeys": interp.Async(onKeys),
			}},
		},
	}); err != nil {
		panic(err)
	}
	code, err := c.RunIR(ir)
	if pending != nil {
		pending(42)
	}
	if removals == 1 && stops == waits {
		switch mode {
		case "play":
			if code == 0 && err == nil && waits == 2 && a.x == 5 {
				return
			}
		case "parallel":
			if code == 0 && err == nil && waits == 2 && a.x == 4 {
				return
			}
		case "sync":
			if err != nil && strings.Contains(err.Error(), "cannot wait in a synchronous callback") && waits == 0 {
				return
			}
		case "cancel":
			if code == -1 && errors.Is(err, context.Canceled) && waits == 1 && a.x == 1 {
				return
			}
		case "panic":
			if code == 2 && err != nil && strings.Contains(err.Error()+out.String(), "after frame") && waits == 1 && a.x == 1 {
				return
			}
		}
	}
	panic(fmt.Sprintf("%s: status %d, %v, output %q, x=%d waits=%d stops=%d removals=%d", mode, code, err, out.String(), a.x, waits, stops, removals))
}
