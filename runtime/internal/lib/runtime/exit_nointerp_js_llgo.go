//go:build js && wasm && (!llgo.interp || llgo.wasm.emscripten)

package runtime

func reportJSExit(low, high int32) {}
