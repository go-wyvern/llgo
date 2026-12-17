// Run the same saved side module twice against the host's live collector.
package main

import (
	"runtime"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp"
)

func main() {
	image := js.Global().Get("image")
	ir := make([]byte, image.Length())
	if js.CopyBytesToGo(ir, image) != len(ir) {
		panic("incomplete side module")
	}
	ctx := interp.NewContext()
	ctx.Target = interp.TargetJSModule
	for range 2 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		code, err := ctx.RunIR(ir)
		if err != nil {
			panic(err)
		}
		if code != 0 {
			panic("side module exited unsuccessfully")
		}
		runtime.ReadMemStats(&after)
		// The side module explicitly collects five times and allocates
		// two large objects. A separate runtime would hide these counters.
		if after.NumGC < before.NumGC+5 || after.TotalAlloc < before.TotalAlloc+(2<<20) {
			panic("side module did not use host GC")
		}
	}
	println("dynamic ok")
}
