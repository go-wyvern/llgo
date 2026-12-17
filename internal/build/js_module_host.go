package build

import (
	_ "embed"
	"slices"
)

//go:embed js_module_loader.js
var jsModuleLoader []byte

func jsModuleHost(c *Config) bool {
	return c.Goos == "js" && c.Goarch == "wasm" && slices.Contains(splitSourcePatchBuildTags(c.Tags), "llgo.dylink")
}

// Unlike a second executable, a dynamically linked package imports the host
// stack, shadow stack and Asyncify state. Keep those symbols visible through
// the final Emscripten link even when the host has no direct callers.
func jsModuleHostFlags() []string {
	return []string{
		"-Wl,--export-table,--export=__stack_pointer,--export=llvm_gc_root_chain,--export=llvm_gc_root_sjlj_replaying",
		"-sBINARYEN_EXTRA_PASSES=--pass-arg=asyncify-export-globals,-O2",
		"-Wno-js-compiler",
	}
}
