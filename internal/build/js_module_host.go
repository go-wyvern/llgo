package build

import (
	_ "embed"
	"slices"
)

//go:embed js_module_loader.js
var jsModuleLoader []byte

//go:embed js_compile_worker.js
var jsCompileWorker []byte

func jsModuleHost(c *Config) bool {
	return c.Goos == "js" && c.Goarch == "wasm" && slices.Contains(splitSourcePatchBuildTags(c.Tags), "llgo.dylink")
}

// Share one native WebAssembly exception tag. A longjmp must cross package
// boundaries without passing through an Emscripten JavaScript invoke wrapper.
const jsModuleSjLj = "-sSUPPORT_LONGJMP=wasm"

// Unlike a second executable, a dynamically linked package imports the host
// stack, shadow stack and Asyncify state. Keep those symbols visible through
// the final Emscripten link even when the host has no direct callers.
func jsModuleHostFlags(base []string) []string {
	// At -O3/-Os/-Oz emcc runs JS+Wasm meta-DCE, which cannot see the
	// Asyncify globals added by Binaryen after emcc collected the exports.
	// Limit just the JS link driver and pass the requested optimization to
	// Binaryen directly. Preserve the compiler and wasm-ld LTO levels.
	flags := slices.Clone(base)
	level := "-O2"
	for i, flag := range flags {
		switch flag {
		case "-O3", "-Os", "-Oz":
			flags[i], level = "-O2", flag
		}
	}
	return append(flags,
		jsModuleSjLj,
		// The loader needs stable host names even under emcc -O2/-O3.
		"-lexports.js",
		"-Wl,--export=__wasm_setjmp,--export=__wasm_setjmp_test,--export=__wasm_longjmp,--export=__c_longjmp",
		"-Wl,--export-table,--export=__stack_pointer,--export=llvm_gc_root_chain,--export=llvm_gc_root_sjlj_replaying",
		"-sBINARYEN_EXTRA_PASSES=--pass-arg=asyncify-export-globals,"+level,
		"-Wno-js-compiler",
	)
}

// A script compiled against this host can omit logical frames as well.
// Older hosts do not advertise this capability and keep the default.
const jsModuleNoCallers = "__llgo_module_nocallers"

// Keep logical caller locations separate from GC roots. Only opt out when
// the caller explicitly selects a build with neither line tables nor stack
// traces. Debugger builds always retain these frames.
func wasmCallerFrames(c *Config) bool {
	if c.Goarch != "wasm" {
		return false
	}
	tags := splitSourcePatchBuildTags(c.Tags)
	return c.PCLNMode != PCLNNone || !slices.Contains(tags, "llgo.wasm.nocallers") ||
		slices.Contains(tags, "llgo.wasm.debugger")
}
