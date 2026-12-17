//go:build js && wasm

package interp

import (
	_ "embed"
	"fmt"
	"io"
	"strings"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp/internal/jsimage"
)

//go:embed run.js
var runJS string

// The Go host and the guest own distinct Wasm memories. JS calls are
// synchronous, but module instantiation and suspended guest fibers are not.
func (c *Context) runIR(ir []byte) (code int, err error) {
	ctx := c.runContext()
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	wasm, factory, err := jsimage.Decode(ir)
	if err != nil {
		return 2, err
	}
	defer func() {
		if v := recover(); v != nil {
			code, err = 2, fmt.Errorf("interp: start js/wasm guest: %v", v)
		}
	}()
	data := js.Global().Get("Uint8Array").New(len(wasm))
	if js.CopyBytesToJS(data, wasm) != len(wasm) {
		return 2, fmt.Errorf("interp: short Wasm copy")
	}
	run := newBrowserRun()
	defer func() {
		if e := run.close(); e != nil && err == nil {
			code, err = 2, e
		}
	}()
	dispatch := c.hosts.browserHost(run)
	defer dispatch.Release()
	var outputErr error
	output := js.FuncOf(func(_ js.Value, args []js.Value) any {
		dst := c.Stdout
		if args[0].Int() == 2 {
			dst = c.Stderr
		}
		if dst != nil && outputErr == nil {
			if args[1].Type() == js.TypeString {
				_, outputErr = io.WriteString(dst, args[1].String())
			} else {
				data := make([]byte, args[1].Length())
				js.CopyBytesToGo(data, args[1])
				_, outputErr = dst.Write(data)
			}
		}
		return nil
	})
	defer output.Release()
	type result struct {
		code       int
		diagnostic string
	}
	done := make(chan result, 1)
	finish := js.FuncOf(func(_ js.Value, args []js.Value) any {
		code := int(uint32(args[0].Int())) | args[1].Int()<<32
		done <- result{code, args[2].String()}
		return nil
	})
	defer finish.Release()
	// An event can wake main and let the guest exit before control returns
	// to the event source. Ignore further events even in that same JS turn.
	exited := js.FuncOf(func(js.Value, []js.Value) any {
		run.closed = true
		return nil
	})
	defer exited.Release()
	launch := js.Global().Get("Function").New("wasm", "factory", "dispatch", "output", "finish", "exited", runJS)
	cancel := launch.Invoke(data, string(factory), dispatch, output, finish, exited)
	select {
	case r := <-done:
		if r.diagnostic != "" {
			return r.code, fmt.Errorf("interp: %s", strings.TrimPrefix(r.diagnostic, "interp: "))
		}
		return r.code, outputErr
	case <-run.failed:
		cancel.Invoke()
		return 2, run.err
	case <-ctx.Done():
		cancel.Invoke()
		return -1, ctx.Err()
	}
}
