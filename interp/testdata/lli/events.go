//go:build llgo && js && wasm && llgo.lli

package main

import (
	_ "embed"
	"runtime"
	"strings"

	"github.com/xgo-dev/llgo/interp"
	"github.com/xgo-dev/llgo/interp/testdata/lli/api"
)

//go:embed events.ll
var events []byte

func checkEvents(c *interp.Context) {
	for range 2 {
		m, err := c.StartLLI(events)
		if err != nil {
			panic(err)
		}
		if m.Code != 39 {
			panic("nested callback did not share global storage")
		}
		if _, err = c.StartLLI(events); err == nil {
			panic("concurrent load")
		}
		runtime.GC()
		if api.Send(1) != 41 || api.Send(1) != 42 {
			panic("callback lost its environment")
		}
		if err = m.Err(); err != nil {
			panic(err)
		}
		api.Send(-1)
		if err = m.Err(); err == nil || !strings.Contains(err.Error(), "host panic") {
			panic("missing host panic")
		}
		if m.Close() != nil || m.Close() != nil || api.Send(1) != 0 {
			panic("stale callback")
		}
	}
}
