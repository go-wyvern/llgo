//go:build js && wasm && llgo

package llivm

import "unsafe"

const LLGoPackage = "link: -Wl,--wrap=dlopen,$LLGO_LLI_ARCHIVE,-lc++,-lc++abi"

//go:linkname Load C.llgo_lli_load
func Load(data unsafe.Pointer, size uint32) int32

//go:linkname Error C.llgo_lli_error
func Error() *byte

//go:linkname Run C.llgo_lli_run
func Run() uint64

//go:linkname Callback C.llgo_lli_callback
func Callback(name *byte, args *uint64) uint64

//go:linkname Unload C.llgo_lli_unload
func Unload()
