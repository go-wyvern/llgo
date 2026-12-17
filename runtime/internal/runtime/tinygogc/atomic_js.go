//go:build llgo && llgo.dylink && js && wasm && llgo.wasm.gc.linear && !llgo.wasm.workers && !nogc && !baremetal

package tinygogc

import "unsafe"

const trackAtomicHeads = true

// RecordAtomic is called only for a freshly allocated, pointer-free block.
// A single worker owns both allocation and collection. If collection happened
// inside Alloc, the object was safely scanned before it reached this point.
func RecordAtomic(p unsafe.Pointer) {
	atomicHeads.remember(blockFromAddr(uintptr(p)))
}
