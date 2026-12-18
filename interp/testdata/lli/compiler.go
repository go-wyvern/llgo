//go:build llgo && js && wasm && llgo.lli && llgo.wasmcompiler && llgo.dylink

package main

import (
	"bytes"
	"runtime"
	"strings"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp"
	"github.com/xgo-dev/llgo/interp/internal/llivm"
)

func init() {
	checkCompiler = compileAndRun
}

func compileAndRun(c *interp.Context) {
	ir := image(js.Global().Get("compilerInput"))
	println("compiler start")
	first, err := llivm.CompileWasm(ir)
	if err != nil {
		panic(err)
	}
	// Test LLVM diagnostics and LLD diagnostics independently. Neither
	// failure may leave stale output or poison the next compilation.
	for _, tc := range []struct{ ir, want string }{
		{"invalid IR", "input.ll"},
		{"define void @main.init() { ret void }", "main.main"},
	} {
		if data, err := llivm.CompileWasm([]byte(tc.ir)); data != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
			panic("missing diagnostic for " + tc.ir)
		}
	}
	runtime.GC()
	// Change the loop count in the LLGo fixture. Both returned modules
	// must still be runnable after LLD has reused its output buffer.
	changed := bytes.Replace(ir, []byte("i32 10000, i32 42"), []byte("i32 1, i32 42"), 1)
	second, err := llivm.CompileWasm(changed)
	if err != nil {
		panic(err)
	}
	if bytes.Equal(first, second) {
		panic("compiler output was reused")
	}
	println("linked", len(first), len(second))
	for _, m := range [][]byte{first, second} {
		if code, err := c.Run(m); err != nil {
			panic(err)
		} else if code != 0 {
			panic("incorrect side module exit code")
		}
	}
	println("compiler ok")
}
