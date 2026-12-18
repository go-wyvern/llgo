//go:build llgo && js && wasm && llgo.lli && llgo.wasmcompiler

package llivm

import (
	"errors"
	"runtime"
	"sync"
	"unsafe"

	llssa "github.com/xgo-dev/llgo/ssa"
)

//go:linkname asyncify C.llgo_asyncify
func asyncify(wasm *byte, size *uint32) *byte

//go:linkname releaseWasm C.llgo_release_wasm
func releaseWasm()

//go:linkname compileWasm C.llgo_compile_wasm
func compileWasm(ir *byte, n uint32, size *uint32) *byte

//go:linkname compileNative C.llgo_compile_native
func compileNative(m unsafe.Pointer, size *uint32) *byte

var compilerMu sync.Mutex

// CompileModule takes ownership of the lowered program. Once LLD has
// finished, its result is independent of the LLVM context. Release the
// latter before Binaryen constructs a second in-memory representation.
func CompileModule(pkg llssa.Package) ([]byte, error) {
	compilerMu.Lock()
	defer compilerMu.Unlock()
	var size uint32
	p := compileNative(unsafe.Pointer(pkg.Module().C), &size)
	pkg.Prog.Dispose()
	return linkedBytes(p, size)
}

// CompileWasm emits a dylink side module from trusted, wasm32 LLGo IR.
// The returned bytes belong to the caller.
func CompileWasm(ir []byte) ([]byte, error) {
	if len(ir) == 0 {
		return nil, errors.New("empty LLVM IR")
	}
	compilerMu.Lock()
	defer compilerMu.Unlock()
	var size uint32
	p := compileWasm(&ir[0], uint32(len(ir)), &size)
	runtime.KeepAlive(ir)
	return linkedBytes(p, size)
}

func linkedBytes(p *byte, size uint32) ([]byte, error) {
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
	defer releaseWasm()
	if p == nil || size == 0 {
		return nil, errors.New("interp: could not instrument Wasm for suspension")
	}
	return append([]byte(nil), unsafe.Slice(p, size)...), nil
}
