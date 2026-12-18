//go:build js && wasm && llgo

package llivm

import "unsafe"

// Keep the raw script ABI entry points when the dynamic host defines them.
// Link directives belong here. LLGo skips Go initialization in C packages.
const LLGoPackage = "link: -Wl,--wrap=dlopen,--export-if-defined=llgo_invoke,--export-if-defined=llgo_string,--export-if-defined=llgo_closure,$LLGO_LLI_ARCHIVE,-lc++,-lc++abi"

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
