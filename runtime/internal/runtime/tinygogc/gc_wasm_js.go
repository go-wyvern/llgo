//go:build js && wasm && llgo.wasm.gc.linear

package tinygogc

import (
	"unsafe"

	c "github.com/xgo-dev/llgo/runtime/internal/clite"
)

func wasmCalloc(nmemb, size uintptr) unsafe.Pointer {
	totalSize := nmemb * size
	if nmemb != 0 && totalSize/nmemb != size {
		return nil
	}
	return wasmCAlloc(totalSize, 0)
}

func wasmMemalign(alignment, size uintptr) unsafe.Pointer {
	if !wasmValidMemalign(alignment) {
		return nil
	}
	return wasmCAlloc(size, alignment)
}

func wasmValidMemalign(alignment uintptr) bool {
	return alignment >= gcScanWordSize && alignment&(alignment-1) == 0
}

//export malloc
func malloc(size uintptr) unsafe.Pointer {
	return wasmCAlloc(size, 0)
}

//export free
func free(ptr unsafe.Pointer) {
	wasmCFree(ptr)
}

//export calloc
func calloc(nmemb, size uintptr) unsafe.Pointer {
	return wasmCalloc(nmemb, size)
}

// Emscripten's musl uses the hidden allocator entry directly in subsystems
// such as atexit. MALLOC=none leaves it for the embedding allocator to supply.
//
//export __libc_calloc
func libcCalloc(nmemb, size uintptr) unsafe.Pointer {
	return wasmCalloc(nmemb, size)
}

//export realloc
func realloc(ptr unsafe.Pointer, size uintptr) unsafe.Pointer {
	return wasmCRealloc(ptr, size)
}

//export memalign
func memalign(alignment, size uintptr) unsafe.Pointer {
	return wasmMemalign(alignment, size)
}

//export posix_memalign
func posixMemalign(result *c.Ulong, alignment, size uintptr) int32 {
	if !wasmValidMemalign(alignment) {
		return 22
	}
	ptr := wasmMemalign(alignment, size)
	if ptr == nil {
		return 12
	}
	// C passes a void **. On memory32 the C slot is four bytes even when
	// Go pointer slots are eight bytes. Preserve the adjacent C stack word.
	*result = c.Ulong(uintptr(ptr))
	return 0
}

//export emscripten_builtin_malloc
func emscripten_builtin_malloc(size uintptr) unsafe.Pointer {
	return wasmCAlloc(size, 0)
}

//export emscripten_builtin_free
func emscripten_builtin_free(ptr unsafe.Pointer) {
	wasmCFree(ptr)
}

//export emscripten_builtin_calloc
func emscripten_builtin_calloc(nmemb, size uintptr) unsafe.Pointer {
	return wasmCalloc(nmemb, size)
}

//export emscripten_builtin_realloc
func emscripten_builtin_realloc(ptr unsafe.Pointer, size uintptr) unsafe.Pointer {
	return wasmCRealloc(ptr, size)
}

//export emscripten_builtin_memalign
func emscripten_builtin_memalign(alignment, size uintptr) unsafe.Pointer {
	return wasmMemalign(alignment, size)
}
