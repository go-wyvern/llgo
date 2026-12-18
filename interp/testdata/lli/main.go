//go:build llgo && js && wasm && llgo.lli

package main

import (
	"syscall/js"

	"github.com/xgo-dev/llgo/interp"
	"github.com/xgo-dev/llgo/interp/testdata/lli/api"
)

func image(input js.Value) []byte {
	data := make([]byte, input.Length())
	if js.CopyBytesToGo(data, input) != len(data) {
		panic("truncated input")
	}
	return data
}

var checkCompiler func(*interp.Context)

func main() {
	ir := image(js.Global().Get("image"))
	side := js.Global().Get("sideModule")
	c := interp.NewContext()
	if checkCompiler != nil {
		checkCompiler(c)
	}
	for range 2 {
		// Deliberately select the opposite compiler before each replay.
		c.Mode, c.Target = interp.JIT, interp.TargetJSModule
		code, err := c.Run(ir)
		if err != nil {
			panic(err)
		}
		if code != 42 || c.Mode != interp.JIT || c.Target != interp.TargetJSModule {
			panic("incorrect IR dispatch")
		}
		if !side.IsUndefined() {
			c.Mode, c.Target = interp.Interpreter, interp.TargetLLI
			got := 0
			api.Subscribe(func(n int) int { got += n; return n })
			code, err := c.Run(image(side))
			if err != nil {
				panic(err)
			}
			if code != 0 || got != 42 || c.Mode != interp.Interpreter || c.Target != interp.TargetLLI {
				panic("incorrect Wasm dispatch")
			}
		}
	}
	if !side.IsUndefined() {
		println("mixed ok")
	}
	c.Mode, c.Target = interp.Interpreter, ""
	checkEvents(c)
	checkSource(c)
	checkClasses(c)
	println("lli ok")
}
