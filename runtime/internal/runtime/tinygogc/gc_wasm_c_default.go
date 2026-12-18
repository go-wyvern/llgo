//go:build js && wasm && llgo.wasm.gc.linear && (!llgo || !llgo.wasmcompiler || llgo.wasm.workers || nogc || baremetal)

package tinygogc

import "unsafe"

func wasmCAlloc(size, alignment uintptr) unsafe.Pointer {
	if alignment == 0 {
		return Alloc(size)
	}
	return AllocAligned(size, alignment)
}

func wasmCFree(unsafe.Pointer) {}

func wasmCRealloc(ptr unsafe.Pointer, size uintptr) unsafe.Pointer {
	return Realloc(ptr, size)
}
