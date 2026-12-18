//go:build llgo && js && wasm && llgo.wasm.gc.linear && llgo.wasmcompiler && !llgo.wasm.workers && !nogc && !baremetal

package tinygogc

import (
	"unsafe"

	c "github.com/xgo-dev/llgo/runtime/internal/clite"
)

// LLVM and the linker keep live pointers in Wasm locals invisible to the
// conservative collector. Hold each C allocation until its matching free.
// Intrusive chains require no second allocation, even during static init.
// The compiler runs on a single worker. Go allocations remain sweep managed.
type cAllocation struct {
	next *cAllocation
	data unsafe.Pointer
	size uintptr
}

// A full native package can hold hundreds of thousands of LLVM objects.
// Keep the exact-pointer lookup short during optimization and destruction.
var cRoots [65536]*cAllocation

func cBucket(ptr unsafe.Pointer) **cAllocation {
	p := uintptr(ptr)
	return &cRoots[(p>>4^p>>16)%uintptr(len(cRoots))]
}

// Look up the exact address returned to C. Never interpret a foreign pointer
// or an arbitrary interior address as a heap header.
func findCAllocation(ptr unsafe.Pointer) **cAllocation {
	link := cBucket(ptr)
	for *link != nil && (*link).data != ptr {
		link = &(*link).next
	}
	return link
}

func wasmCAlloc(size, alignment uintptr) unsafe.Pointer {
	const header = unsafe.Sizeof(cAllocation{})
	const limit = ^uintptr(0) - (bytesPerBlock - 1)
	// wasm32 max_align_t is 16. The collector aligns the allocation base.
	if alignment < 16 {
		alignment = 16
	}
	if size == 0 {
		size = 1
	}
	padding := alignment - 1
	if alignment <= allocationAlignment {
		padding = (alignment - header%alignment) & (alignment - 1)
	}
	if padding > limit-header || size > limit-header-padding {
		return nil
	}
	h := (*cAllocation)(Alloc(header + padding + size))
	if h == nil {
		return nil
	}
	p := unsafe.Add(unsafe.Pointer(h), header)
	h.data = unsafe.Add(p, -uintptr(p)&(alignment-1))
	h.size = size
	bucket := cBucket(h.data)
	h.next = *bucket
	*bucket = h
	return h.data
}

func wasmCFree(ptr unsafe.Pointer) {
	if ptr == nil {
		return
	}
	link := findCAllocation(ptr)
	if h := *link; h != nil {
		*link = h.next
		freeBlock(unsafe.Pointer(h), false)
	}
}

func wasmCRealloc(ptr unsafe.Pointer, size uintptr) unsafe.Pointer {
	if ptr == nil {
		return wasmCAlloc(size, 0)
	}
	h := *findCAllocation(ptr)
	if h == nil {
		return nil
	}
	if size == 0 {
		wasmCFree(ptr)
		return nil
	}
	if size <= h.size {
		h.size = size
		return ptr
	}
	next := wasmCAlloc(size, 0)
	if next != nil {
		c.Memcpy(next, ptr, h.size)
		wasmCFree(ptr)
	}
	return next
}
