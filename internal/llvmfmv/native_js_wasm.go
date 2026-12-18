package llvmfmv

import (
	"unsafe"

	"github.com/xgo-dev/llvm"
)

// CPU function multiversioning uses native LLVM metadata extensions.
// A wasm32 script never runs the ARM64 or x86 multi-versioning passes.
const noNativeFMV = "llvmfmv: CPU adapters are unavailable on WebAssembly"

func visitAdapterAttrs(call llvm.Value, visit func(int, llvm.Attribute)) { panic(noNativeFMV) }
func adapterAttributeKey(call llvm.Value) string                         { panic(noNativeFMV) }
func validateAdapterCall(call llvm.Value) error                          { panic(noNativeFMV) }
func adapterBundles(call llvm.Value) []unsafe.Pointer                    { panic(noNativeFMV) }
func copyAdapterPHIProperties(src, dst llvm.Value)                       { panic(noNativeFMV) }
func disposeAdapterBundles(bundles []unsafe.Pointer)                     { panic(noNativeFMV) }
func adapterOuterCall(b llvm.Builder, fn llvm.Value, args []llvm.Value, normal, unwind llvm.BasicBlock, bundles []unsafe.Pointer) llvm.Value {
	panic(noNativeFMV)
}
func copyOutlineCallAttrs(src, dst llvm.Value) { panic(noNativeFMV) }
func hasOutlineAttrs(src llvm.Value) bool      { panic(noNativeFMV) }
func hasOutlineBundles(src llvm.Value) bool    { panic(noNativeFMV) }
