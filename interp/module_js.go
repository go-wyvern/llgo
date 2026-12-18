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
	m, err := c.StartModule(ir)
	if err != nil {
		if c.runContext().Err() != nil {
			return -1, err
		}
		return 2, err
	}
	m.Close()
	return m.Code, nil
}

// Module owns a dynamic package's globals and function table entries.
type Module struct {
	handle js.Value
	base   unsafe.Pointer
	once   sync.Once
	s      *lliSession
	Code   int // exit code returned by a script main, zero for a regular package
}

// Err reports an error raised by a script callback after main returned.
func (m *Module) Err() error {
	if m.s != nil {
		return m.s.status()
	}
	return nil
}

// Close releases the module. First stop its goroutines and unsubscribe all
// events. For script modules, active callbacks keep the module alive until
// they return. For ordinary packages the caller must wait. Close is idempotent.
func (m *Module) Close() {
	if m.s != nil {
		// A suspended callback still needs the table entries on rewind.
		m.s.drain.Store(true)
		m.s.close()
		return
	}
	m.unload()
}

func (m *Module) unload() {
	m.once.Do(func() {
		m.handle.Call("close")
		moduleRoots.Delete(m.base)
		m.base = nil
		m.handle = js.Undefined()
	})
}

// StartModule runs a trusted package and keeps it linked after main returns.
// Use this instead of Run when the host retains callbacks from the script.
// The caller owns the returned module and is responsible for calling Close.
func (c *Context) StartModule(ir []byte) (module *Module, err error) {
	if err := c.runContext().Err(); err != nil {
		return nil, err
	}
	info, err := jsimage.Layout(ir)
	if err != nil {
		return nil, err
	}
	const word = uint32(unsafe.Sizeof(unsafe.Pointer(nil)))
	roots := make([]unsafe.Pointer, (info.Memory+info.MemoryAlign+word-1)/word)
	base := unsafe.Pointer(&roots[0])
	mask := uintptr(info.MemoryAlign - 1)
	ptr := (uintptr(base) + mask) &^ mask
	handle, err := loadModule(ir, info, ptr)
	if err != nil {
		return nil, err
	}
	moduleRoots.Store(base, roots)
	m := &Module{base: base, handle: handle}
	defer func() {
		if module == nil {
			m.Close()
		}
	}()
	if callbacks := handle.Get("callbacks"); !callbacks.IsUndefined() {
		if err := m.startScript(c, callbacks); err != nil {
			return nil, err
		}
	} else {
		entry := uintptr(handle.Get("entry").Int())
		moduleCall(entry)
		moduleCall(entry + 1)
	}
	return m, nil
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
