//go:build js && wasm && llgo.interp && !llgo.wasm.emscripten

package runtime

import _ "unsafe"

// Preserve an explicit syscall.Exit separately from the runtime's panic
// exit. Emscripten exit status is i32 while Go int is 64 bits.
//
//go:linkname reportJSExit C.llgo_js_report_exit
func reportJSExit(low, high int32)
