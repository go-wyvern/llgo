//go:build llgo && js && wasm && llgo.dylink

package interp

import (
	"fmt"
	"sync"
	"syscall/js"
	"unsafe"

	"github.com/xgo-dev/llgo/interp/internal/jsimage"
)

// A dylink data segment is outside the host static GC boundaries. Retain
// scanned Go storage explicitly while only a numeric offset is visible to
// the loader. Escaped pointers (including panic diagnostics) must keep it
// alive after a call, so do not explicitly free the backing allocation.
var moduleRoots sync.Map

// An LLGo function value consists of the entry and a nil closure environment.
// Call through the shared table, keeping JS off the call stack during yields.
//
//go:noinline
func moduleCall(index uintptr) {
	fn := [2]uintptr{index, 0}
	(*(*func())(unsafe.Pointer(&fn)))()
}

func (c *Context) runJSModule(ir []byte) (int, error) {
	if err := c.runContext().Err(); err != nil {
		return -1, err
	}
	info, err := jsimage.Layout(ir)
	if err != nil {
		return 2, err
	}
	const word = uint32(unsafe.Sizeof(unsafe.Pointer(nil)))
	roots := make([]unsafe.Pointer, (info.Memory+info.MemoryAlign+word-1)/word)
	base := unsafe.Pointer(&roots[0])
	moduleRoots.Store(base, roots)
	defer moduleRoots.Delete(base)
	mask := uintptr(info.MemoryAlign - 1)
	ptr := (uintptr(base) + mask) &^ mask
	handle, err := loadModule(ir, info, ptr)
	if err != nil {
		return 2, err
	}
	defer handle.Call("close")
	entry := uintptr(handle.Get("entry").Int())
	moduleCall(entry)
	moduleCall(entry + 1)
	return 0, nil
}

func loadModule(ir []byte, info jsimage.ModuleLayout, ptr uintptr) (v js.Value, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("interp: load dynamic module: %v", r)
		}
	}()
	load := js.Global().Get("__llgoDynamic")
	if load.Type() != js.TypeFunction {
		return v, fmt.Errorf("interp: missing LLGo dynamic host loader")
	}
	bytes := js.Global().Get("Uint8Array").New(len(ir))
	if js.CopyBytesToJS(bytes, ir) != len(ir) {
		return v, fmt.Errorf("interp: incomplete dynamic module")
	}
	return load.Invoke(bytes, int(ptr), int(info.Table), int(info.TableAlign)), nil
}
