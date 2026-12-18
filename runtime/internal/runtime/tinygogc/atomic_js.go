//go:build llgo && (llgo.dylink || llgo.lli) && js && wasm && llgo.wasm.gc.linear && !llgo.wasm.workers && !nogc && !baremetal

package tinygogc

import (
	"unsafe"

	"github.com/xgo-dev/llgo/runtime/internal/wasmcontext"
)

const trackAtomicHeads = true

// RecordAtomic is called only for a freshly allocated, pointer-free block.
// A single worker owns both allocation and collection. If collection happened
// inside Alloc, the object was safely scanned before it reached this point.
func RecordAtomic(p unsafe.Pointer) {
	atomicHeads.remember(blockFromAddr(uintptr(p)))
}

// Only the single-worker dynamic runtime interns immutable interface
// boxes. Drop the entire cache before scanning globals so it never extends
// the lifetime of a value, a module or a finalizable object.
var InterfaceBoxes [64]unsafe.Pointer

func clearInterfaceBoxes() { InterfaceBoxes = [64]unsafe.Pointer{} }

// One worker owns marking. A larger work list avoids repeatedly walking
// the whole heap when scanning wide collections of boxed values. Store
// block indices, not addresses, and retain the normal overflow fallback.
var markWork [4096]uintptr

// Cached stacks are still explicitly rooted. Always trace the intrusive
// list links, even when the entire stack payload is known to be clear.
func stackScanEnd(start, end uintptr) uintptr {
	const header = unsafe.Sizeof(rootAllocation{})
	if end-start >= header+AtomicMinSize && wasmcontext.CachedStack(unsafe.Pointer(start+header)) {
		return start + header
	}
	return end
}
