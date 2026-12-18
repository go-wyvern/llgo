//go:build llgo && js && wasm && llgo.lli && llgo.wasmcompiler

package llivm

import (
	"errors"
	"runtime"
	"sync"
	"unsafe"
)

//go:linkname asyncify C.llgo_asyncify
func asyncify(wasm *byte, size *uint32) *byte

//go:linkname compileWasm C.llgo_compile_wasm
func compileWasm(ir *byte, n uint32, size *uint32) *byte

var compilerMu sync.Mutex

// CompileWasm emits a dylink side module from trusted, wasm32 LLGo IR.
// The LLVM and LLD buffers are borrowed until the next call.
func CompileWasm(ir []byte) ([]byte, error) {
	if len(ir) == 0 {
		return nil, errors.New("empty LLVM IR")
	}
	compilerMu.Lock()
	defer compilerMu.Unlock()
	var size uint32
	p := compileWasm(&ir[0], uint32(len(ir)), &size)
	runtime.KeepAlive(ir)
	if p == nil {
		return nil, errors.New("LLVM returned no result")
	}
	if size == 0 {
		var n int
		for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
			n++
		}
		return nil, errors.New(string(unsafe.Slice(p, n)))
	}
	p = asyncify(p, &size)
	if p == nil || size == 0 {
		return nil, errors.New("interp: could not instrument Wasm for suspension")
	}
	return append([]byte(nil), unsafe.Slice(p, size)...), nil
}
