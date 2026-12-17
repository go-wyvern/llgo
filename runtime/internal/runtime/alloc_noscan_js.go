//go:build llgo && llgo.dylink && js && wasm && llgo.wasm.gc.linear && !llgo.wasm.workers && !nogc && !baremetal

package runtime

import (
	"unsafe"

	"github.com/xgo-dev/llgo/runtime/internal/runtime/tinygogc"
)

// Only pointer-free allocations qualify. In particular, C malloc, goroutine
// stacks and dynamically loaded package globals must still be scanned.
func AllocAtomicU(size uintptr) unsafe.Pointer {
	p := AllocU(size)
	if size >= tinygogc.AtomicMinSize {
		tinygogc.RecordAtomic(p)
	}
	return p
}

// The linear allocator already clears reused blocks.
func AllocAtomicZ(size uintptr) unsafe.Pointer { return AllocAtomicU(size) }
