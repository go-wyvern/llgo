//go:build llgo && js && wasm && llgo.lli && llgo.wasmcompiler && llgo.dylink

package main

import (
	"bytes"
	"runtime"
	"strings"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp"
	"github.com/xgo-dev/llgo/interp/internal/llivm"
	"github.com/xgo-dev/llgo/interp/testdata/lli/api"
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

	// Exercise the public compiler separately from the post-ABI fixture.
	jit := interp.NewContext(interp.JIT)
	if code, err := jit.Compile("bad.go", []byte("package main; func main() { missing() }")); err == nil || code != nil {
		panic("invalid source accepted")
	}
	code, err := jit.Compile("main.go", []byte("package main; func main() {}"))
	if err != nil {
		panic(err)
	}
	if !bytes.HasPrefix(code, []byte("\x00asm")) || !bytes.Contains(code, []byte("dylink.0")) ||
		!bytes.Contains(code, []byte("__llgo_script_v1")) || jit.Mode != interp.JIT {
		panic("JIT did not produce a script module")
	}
	println("jit compile ok")
	if exit, err := c.Run(code); err != nil || exit != 0 {
		panic("empty script failed")
	}
	const path = "github.com/xgo-dev/llgo/interp/testdata/lli/api"
	pkg, err := jit.CheckPackage(path, map[string][]byte{"api.go": []byte(`package api
type Counter struct{}
func New(n int) *Counter
func (c *Counter) Add(n int) int
func Subscribe(fn func(int) int)
func WaitNextFrame()
func Send(n int) int`)})
	if err != nil {
		panic(err)
	}
	jit.Imports = interp.Imports{path: pkg.Types}
	code, err = jit.Compile("game.go", []byte(program))
	if err != nil {
		panic(err)
	}
	jit.Imports = nil
	replay := interp.NewContext(interp.Interpreter)
	for range 2 {
		m, err := replay.StartModule(code)
		if err != nil {
			panic(err)
		}
		runtime.GC()
		if api.Send(1) != 41 || api.Send(1) != 42 || m.Code != 0 || m.Err() != nil {
			panic("invalid suspended Wasm callback")
		}
		m.Close()
		m.Close()
		if api.Send(1) != 0 {
			panic("closed callback still active")
		}
	}
	println("jit callbacks ok")
}
