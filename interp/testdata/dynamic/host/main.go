// Run the same saved side module twice against the host's live collector.
package main

import (
	"runtime"
	"syscall/js"
	_ "time"

	"github.com/xgo-dev/llgo/interp"
	"github.com/xgo-dev/llgo/interp/testdata/dynamic/shared"
)

func main() {
	image := js.Global().Get("image")
	ir := make([]byte, image.Length())
	if js.CopyBytesToGo(ir, image) != len(ir) {
		panic("incomplete side module")
	}
	ctx := interp.NewContext()
	ctx.Target = interp.TargetJSModule
	for round := range 2 {
		shared.Current.Value = 30 + round
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		module, err := ctx.StartModule(ir)
		if err != nil {
			panic(err)
		}
		runtime.GC()
		if shared.Send(1) != 41 || shared.Send(1) != 42 {
			panic("callback did not resume")
		}
		shared.Stop()
		module.Close()
		module.Close()
		if shared.Current.Value != 42+round || shared.Initialized != 1 {
			panic("script did not mutate host data")
		}
		runtime.ReadMemStats(&after)
		// The side module explicitly collects five times and allocates
		// a series of large objects. A separate runtime would hide these counters.
		if after.NumGC < before.NumGC+5 || after.TotalAlloc < before.TotalAlloc+(2<<20) {
			panic("side module did not use host GC")
		}
	}
	println("dynamic ok")
}
