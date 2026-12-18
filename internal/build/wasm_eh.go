package build

import (
	"slices"

	"github.com/xgo-dev/llgo/internal/crosscompile"
	"github.com/xgo-dev/llgo/internal/jsmodule"
	"github.com/xgo-dev/llvm"
)

// Emscripten can select native Wasm SjLj through SUPPORT_LONGJMP=wasm. LLVM
// requires the feature on each caller's IR function, even when emcc receives
// -fwasm-exceptions. Declaring the capability does not select the EH mode:
// Emscripten's default JS SjLj and explicit native SjLj keep their own lowering.
func applyEmscriptenEHFeature(ctx *context, mod llvm.Module) {
	profile := ctx.crossCompile.WasmProfile
	if profile != crosscompile.WasmProfileJ32 && profile != crosscompile.WasmProfileJ64 {
		return
	}
	setWasmEHFeatures(mod, slices.Contains(ctx.crossCompile.CCFLAGS, "-pthread"))
}

func setWasmEHFeatures(mod llvm.Module, threads bool) {
	jsmodule.SetEHFeatures(mod, threads)
}
