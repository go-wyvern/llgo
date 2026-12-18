// This GoJS host only receives the saved image. No compiler or guest source.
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
	"github.com/xgo-dev/llgo/interp/internal/jsimage"
)

type actor struct {
	x, stops int
	tick     func(*actor) int
	done     func()
}

func (a *actor) Move(dx int) int {
	if dx < 0 {
		panic("bad move")
	}
	a.x += dx
	return a.x
}

func (a *actor) On(tick func(*actor) int, done func()) func() {
	// Simulate an event already queued when the old subscription was removed.
	if a.tick != nil && (a.stops != 1 || a.tick(a) != 0) {
		panic("unsubscribe failed")
	}
	a.tick, a.done = tick, done
	return func() { a.stops++ }
}

type service struct{ item counter }

func (s *service) Lookup() *counter { return &s.item }

type counter struct {
	position // Move is promoted and reachable only via automatic linking.
	ticks    []func()
}

type position struct{ x int }

func (p *position) Move(dx int) int {
	p.x += dx
	return p.x
}

func (c *counter) OnTick(f func()) { c.ticks = append(c.ticks, f) }

func main() {
	input := js.Global().Get("gameIR")
	ir := make([]byte, input.Length())
	js.CopyBytesToGo(ir, input)
	// A valid container can still contain a module rejected by the browser.
	// The async factory must settle on rejection and permit another run.
	_, factory, err := jsimage.Decode(ir)
	if err != nil {
		panic(err)
	}
	invalid, err := jsimage.Encode([]byte("\x00asm\x01\x00\x00\x00\xff"), factory)
	if err != nil {
		panic(err)
	}
	if code, err := interp.NewContext().RunIR(invalid); code != 2 || err == nil || !strings.Contains(err.Error(), "CompileError") {
		panic(fmt.Sprintf("invalid module: code=%d err=%v", code, err))
	}
	for _, mode := range []string{
		"first", "second", "panic", "exit", "missing", "wrong", "cancel",
		"events", "eventpanic", "eventlastpanic", "eventexit", "eventhostpanic",
		"eventcancel", "events", "linked", "first",
	} {
		run(ir, mode)
	}
	js.Global().Set("result", "success")
}

func run(ir []byte, mode string) {
	c := interp.NewContext()
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.RunContext = ctx
	calls := 0
	n := 20
	if mode == "second" {
		n = 40
	}
	a := new(actor)
	s := new(service)
	funcs := map[string]any{
		"Lookup": func(id int) *actor {
			if id == 1 {
				return a
			}
			return nil
		},
		"Choose": func(v *actor, f func(*actor) *actor) *actor { return f(v) },
		"Start": func() {
			var timer js.Func
			timer = js.FuncOf(func(js.Value, []js.Value) any {
				defer timer.Release()
				if mode == "linked" {
					for _, tick := range s.item.ticks {
						tick()
					}
					return nil
				}
				if mode == "eventcancel" {
					cancel()
					return nil
				}
				x := a.tick(a)
				if mode != "events" {
					return nil
				}
				if x != 1 || a.tick(a) != 3 {
					panic("event results")
				}
				a.done()
				if a.tick(a) != 0 {
					panic("callback ran after guest exit")
				}
				return nil
			})
			js.Global().Call("setTimeout", timer, 0)
		},
		"Mode": func() string {
			if mode == "cancel" {
				cancel()
			}
			return mode
		},
		"Apply": func(f func(int) int) int { return f(n) },
		"Add":   func(x int) int { calls++; return x + 1 },
		"Check": func(x int64, b []byte) error {
			if x != 9007199254740993 || !bytes.Equal(b, []byte{0, 255}) {
				panic("lossy host arguments")
			}
			return errors.New("expected error")
		},
	}
	if mode == "wrong" {
		funcs["Mode"] = func() int { return 0 }
	}
	if mode != "missing" {
		if err := c.RegisterPackage(interp.HostPackage{
			Path: "example.org/engine/v4", Name: "engine", Funcs: funcs,
			Objects: map[string]interp.HostObject{
				"Actor": {
					Type:    reflect.TypeFor[*actor](),
					Methods: map[string]any{"Move": (*actor).Move, "On": (*actor).On},
				},
			},
		}); err != nil {
			panic(err)
		}
	}
	if mode == "linked" {
		if err := c.LinkPackage(interp.HostPackage{
			Path: "example.org/auto/v2/link", ImportPath: "example.org/auto/v2", Name: "auto",
			Objects: map[string]interp.HostObject{"Counter": {Type: reflect.TypeFor[*counter]()}},
		}, s); err != nil {
			panic(err)
		}
	}
	c.Mode = interp.Interpreter
	code, err := c.Run(ir)
	if strings.HasPrefix(mode, "event") && (a.stops != 2 || a.tick(a) != 0) {
		panic(fmt.Sprintf("%s: cleanup count %d, Run error %v, output %q", mode, a.stops, err, out.String()))
	}
	switch mode {
	case "linked":
		if code == 0 && err == nil && s.item.x == 3 && len(s.item.ticks) == 3 {
			// The host retained all callbacks. None may re-enter a stopped guest.
			for _, tick := range s.item.ticks {
				tick()
			}
			return
		}
	case "events":
		if code == 0 && err == nil && a.x == 3 {
			return
		}
	case "eventpanic", "eventlastpanic":
		if err != nil && strings.Contains(err.Error(), "event failure") {
			return
		}
	case "eventexit":
		if code == 7 && err == nil {
			return
		}
	case "eventhostpanic":
		if err != nil && strings.Contains(err.Error(), "bad move") {
			return
		}
	case "panic":
		if code == 2 && err != nil && strings.Contains(out.String(), "guest panic") {
			return
		}
	case "exit":
		if code == 2 && err == nil {
			return
		}
	case "cancel", "eventcancel":
		if code == -1 && errors.Is(err, context.Canceled) {
			return
		}
	case "wrong", "missing":
		if err != nil && strings.Contains(err.Error(), "example.org/engine/v4.Mode") {
			return
		}
	default:
		want := fmt.Sprintf("main.go %d expected error\n", n+2)
		if code == -9007199254740993 && err == nil && calls == 1 && out.String() == want {
			return
		}
	}
	panic(fmt.Sprintf("Run(%s): status %d, %v, calls %d, output %q", mode, code, err, calls, out.String()))
}
