// This GoJS host only receives the saved image. No compiler or guest source.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp"
)

func main() {
	input := js.Global().Get("gameIR")
	ir := make([]byte, input.Length())
	js.CopyBytesToGo(ir, input)
	for _, mode := range []string{"first", "second", "panic", "exit", "missing", "wrong", "cancel", "first"} {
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
	funcs := map[string]any{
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
		if err := c.RegisterPackage(interp.HostPackage{Path: "example.org/engine/v4", Name: "engine", Funcs: funcs}); err != nil {
			panic(err)
		}
	}
	code, err := c.RunIR(ir)
	switch mode {
	case "panic":
		if code == 2 && err != nil && strings.Contains(out.String(), "guest panic") {
			return
		}
	case "exit":
		if code == 2 && err == nil {
			return
		}
	case "cancel":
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
	panic(fmt.Sprintf("RunIR(%s): status %d, %v, calls %d, output %q", mode, code, err, calls, out.String()))
}
