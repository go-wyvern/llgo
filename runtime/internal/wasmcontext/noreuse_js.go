//go:build llgo && js && wasm && (!llgo.wasm.fibercache || !llgo.wasm.gc.linear || llgo.wasm.workers)

package wasmcontext

const reuseStacks = false
