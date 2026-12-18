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
func asyncify(wasm *byte, size *uint32, leaves *byte, length uint32, count *uint32, editable uint32) *byte

//go:linkname releaseWasm C.llgo_release_wasm
func releaseWasm()

//go:linkname compileWasm C.llgo_compile_wasm
func compileWasm(ir *byte, n uint32, size *uint32) *byte

//go:linkname compileNative C.llgo_compile_native
func compileNative(m unsafe.Pointer, size *uint32, profile *Profile, level uint32, symbols *byte, length, patch uint32) *byte

//go:linkname now C.emscripten_get_now
func now() float64

// Profile is populated synchronously by llgo_compile_native (first eight
// doubles) and the Go driver. Durations use the worker's monotonic clock.
type Profile struct {
	Functions, VerifyMs, OptimizeMs, OptimizedFunctions float64
	CodegenMs, ObjectBytes, LinkMs, LinkedBytes         float64
	DisposeMs, AsyncifyMs                               float64
	LeafImports                                         uint32
}

var compilerMu sync.Mutex

// CompileModule takes ownership of the lowered program. Once LLD has
// finished, its result is independent of the LLVM context. Release the
// latter before Binaryen constructs a second in-memory representation.
func CompileModule(pkg llssa.Package, profile *Profile, level uint32, leaves []byte, symbols []byte, patch bool) ([]byte, error) {
	compilerMu.Lock()
	defer compilerMu.Unlock()
	var size uint32
	var update uint32
	if patch {
		update = 1
	}
	p := compileNative(unsafe.Pointer(pkg.Module().C), &size, profile, level, unsafe.SliceData(symbols), uint32(len(symbols)), update)
	runtime.KeepAlive(symbols)
	var start float64
	if profile != nil {
		start = now()
	}
	pkg.Prog.Dispose()
	if profile != nil {
		profile.DisposeMs = now() - start
	}
	return linkedBytes(p, size, profile, leaves, uint32(len(symbols)))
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
	return linkedBytes(p, size, nil, nil, 0)
}

func linkedBytes(p *byte, size uint32, profile *Profile, leaves []byte, editable uint32) ([]byte, error) {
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
	var start float64
	if profile != nil {
		start = now()
	}
	var count uint32
	p = asyncify(p, &size, unsafe.SliceData(leaves), uint32(len(leaves)), &count, editable)
	runtime.KeepAlive(leaves)
	if profile != nil {
		profile.LeafImports = count
		profile.AsyncifyMs = now() - start
	}
	defer releaseWasm()
	if p == nil || size == 0 {
		return nil, errors.New("interp: could not instrument Wasm for suspension")
	}
	return append([]byte(nil), unsafe.Slice(p, size)...), nil
}
