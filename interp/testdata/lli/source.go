//go:build llgo && js && wasm && llgo.lli

package main

import (
	"bytes"
	"runtime"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp"
	"github.com/xgo-dev/llgo/interp/testdata/lli/api"
)

const program = `package main

import "github.com/xgo-dev/llgo/interp/testdata/lli/api"

func main() {
 counter := api.New(38)
 api.Subscribe(func(n int) int {
  api.WaitNextFrame()
  return counter.Add(n)
 })
 defer func() {
   if recover()!=nil { api.Send(2) }
 }()
 panic("recovered")
}
`

func checkSource(c *interp.Context) {
	input := js.Global().Get("bundle")
	if input.IsUndefined() {
		return
	}
	data := make([]byte, input.Length())
	js.CopyBytesToGo(data, input)
	var err error
	c.Imports, err = interp.ReadImports(data)
	if err != nil {
		panic(err)
	}
	ir, err := c.CompileIR("game.go", []byte(program))
	if err != nil {
		panic(err)
	}
	if !bytes.Contains(ir, []byte("main.main")) {
		panic("expected LLVM IR")
	}
	c.Imports = nil
	for range 2 {
		m, err := c.StartLLI(ir)
		if err != nil {
			panic(err)
		}
		runtime.GC()
		if api.Send(1) != 41 || api.Send(1) != 42 {
			panic("incorrect compiled callback")
		}
		if err := m.Close(); err != nil {
			panic(err)
		}
	}
	println("source ok", len(ir))
}
