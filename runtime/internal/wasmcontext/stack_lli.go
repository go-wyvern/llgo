//go:build llgo && wasm && llgo.lli && !llgo.wasm.emscripten.memory64

package wasmcontext

// Compiler callbacks enter recursive Go type checking and SSA construction
// on a fiber. The LLVM interpreter can reenter these fibers from C++.
const defaultStackSize = uintptr(1 << 20)
