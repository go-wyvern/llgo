//go:build llgo && js && wasm && llgo.lli

package main

import (
	"syscall/js"

	"github.com/xgo-dev/llgo/interp"
)

func main() {
	input := js.Global().Get("image")
	ir := make([]byte, input.Length())
	if js.CopyBytesToGo(ir, input) != len(ir) {
		panic("truncated input")
	}
	c := interp.NewContext()
	c.Target = interp.TargetLLI
	for range 2 {
		code, err := c.RunIR(ir)
		if err != nil {
			panic(err)
		}
		if code != 42 {
			panic("wrong result")
		}
	}
	checkEvents(c)
	checkSource(c)
	checkClasses(c)
	println("lli ok")
}
