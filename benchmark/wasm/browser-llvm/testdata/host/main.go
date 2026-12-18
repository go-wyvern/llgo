// Compile for js/wasm with llgo.dylink. The browser supplies the module
// emitted by the LLVM worker, never a precompiled copy of the script.
package main

import (
	"syscall/js"

	"github.com/xgo-dev/llgo/interp"
)

func main() {
	image := js.Global().Get("image")
	ir := make([]byte, image.Length())
	if js.CopyBytesToGo(ir, image) != len(ir) {
		panic("incomplete module")
	}
	ctx := interp.NewContext()
	ctx.Target = interp.TargetJSModule
	code, err := ctx.RunIR(ir)
	if err != nil || code != 0 {
		panic("RunIR failed")
	}
	js.Global().Set("ranIR", true)
}
