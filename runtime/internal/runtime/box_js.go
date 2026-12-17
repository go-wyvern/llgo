//go:build llgo && llgo.dylink && js && wasm && llgo.wasm.gc.linear && !llgo.wasm.workers && !nogc && !baremetal

package runtime

import (
	"unsafe"

	"github.com/xgo-dev/llgo/runtime/internal/runtime/tinygogc"
)

// BoxEface shares immutable copies of a struct containing only an any.
// Compare both interface words by identity. Comparing values would panic on
// slices and maps and could discard distinctions such as signed zero.
// The single worker cannot collect between a hit and the caller's root store.
func BoxEface(v any) unsafe.Pointer {
	e := *(*eface)(unsafe.Pointer(&v))
	index := (uintptr(e.data) >> 3) % uintptr(len(tinygogc.InterfaceBoxes))
	slot := &tinygogc.InterfaceBoxes[index]
	if p := (*eface)(*slot); p != nil && p._type == e._type && p.data == e.data {
		return *slot
	}
	box := (*eface)(AllocU(unsafe.Sizeof(e)))
	*box = e
	*slot = unsafe.Pointer(box)
	return unsafe.Pointer(box)
}
