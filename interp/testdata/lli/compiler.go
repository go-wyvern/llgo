//go:build llgo && js && wasm && llgo.lli && llgo.wasmcompiler && llgo.dylink

package main

import (
	"bytes"
	"go/types"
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
	jit.Imports, err = interp.ReadImports(image(js.Global().Get("bundle")))
	if err != nil {
		panic(err)
	}
	checkFrontendImports(jit)
	// Exercise the real loader contract, including builds that reused the
	// host package archive. A declaration alone cannot prove this fact.
	const add = "github.com/xgo-dev/llgo/interp/testdata/lli/api.(*Counter).Add"
	facts := js.Global().Get("__llgoDynamic").Get("noRecover")
	if facts.Type() != js.TypeString || !strings.Contains("\x00"+facts.String()+"\x00", "\x00"+add+"\x00") {
		panic("missing host method facts")
	}
	// A disposable worker observes exactly one independent copy, even
	// when the frontend rejects a previous input.
	linker := js.Global().Get("__llgoDynamic")
	outputs := js.Global().Get("Array").New()
	linker.Set("publishModule", outputs.Get("push").Call("bind", outputs))
	if code, err := jit.Compile("bad.go", []byte("package main; func main() { missing() }")); err == nil || code != nil {
		panic("invalid source accepted")
	}
	code, err := jit.Compile("main.go", []byte("package main; func main() {}"))
	if err != nil {
		panic(err)
	}
	linker.Delete("publishModule")
	if outputs.Length() != 1 || !bytes.Equal(code, image(outputs.Index(0))) {
		panic("wrong compiler worker output")
	}
	outputs.Index(0).SetIndex(0, 1)
	if !bytes.HasPrefix(code, []byte("\x00asm")) || !bytes.Contains(code, []byte("dylink.0")) ||
		bytes.Contains(code, []byte("__llgo_script_v1")) || !bytes.Contains(code, []byte("main.main")) || jit.Mode != interp.JIT {
		panic("JIT did not produce a native module")
	}
	println("jit compile ok")
	if exit, err := c.Run(code); err != nil || exit != 0 {
		panic("empty script failed")
	}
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
		// Native callbacks are ordinary Go closures owned by the host.
		api.Subscribe(nil)
		m.Close()
		m.Close()
	}
	println("jit callbacks ok")
}

func checkFrontendImports(c *interp.Context) {
	const path = "github.com/xgo-dev/llgo/interp/testdata/lli/api"
	pkg, err := c.Import(path)
	if err != nil {
		panic(err)
	}
	host := c.Imports[path].Scope().Lookup("Counter").Type().(*types.Named)
	count := host.NumMethods()
	counter := pkg.Scope().Lookup("Counter").Type().(*types.Named)

	// A frontend may add overloads with a synthetic, package-less
	// interface method. These have no implementation in the host.
	blank := types.NewFunc(0, nil, "_", types.NewSignatureType(nil, nil, nil, nil, nil, false))
	marker := types.NewInterfaceType([]*types.Func{blank}, nil)
	recv := types.NewVar(0, pkg, "recv", counter)
	params := types.NewTuple(types.NewVar(0, pkg, "overload", marker))
	sig := types.NewSignatureType(recv, nil, nil, params, nil, false)
	counter.AddMethod(types.NewFunc(0, pkg, "Synthetic", sig))

	again, err := c.Import(path)
	if err != nil || again != pkg || counter.NumMethods() != count+1 {
		panic("frontend lost its synthetic method or package identity")
	}
	if host.NumMethods() != count || c.Imports[path].Scope().Lookup("Counter").Type() != host {
		panic("frontend changed the native host method set")
	}
}
