package build

import (
	"slices"
	"testing"
)

func TestWasmCallerFrames(t *testing.T) {
	for _, test := range []struct {
		arch, tags string
		mode       PCLNMode
		want       bool
	}{
		{"arm64", "", PCLNNone, false},
		{"wasm", "", PCLNNone, true},
		{"wasm", "llgo.wasm.nocallers", PCLNEmbedded, true},
		{"wasm", "llgo.wasm.nocallers", PCLNExternal, true},
		{"wasm", "llgo.dylink,llgo.wasm.nocallers", PCLNNone, false},
		{"wasm", "llgo.wasm.nocallers,llgo.wasm.debugger", PCLNNone, true},
	} {
		c := &Config{Goarch: test.arch, Tags: test.tags, PCLNMode: test.mode}
		if got := wasmCallerFrames(c); got != test.want {
			t.Errorf("%+v: got %v", test, got)
		}
	}
}

func TestJSModuleHostFlags(t *testing.T) {
	for _, test := range []struct{ input, driver, binaryen string }{
		{"-O0", "-O0", "-O2"},
		{"-O1", "-O1", "-O2"},
		{"-O2", "-O2", "-O2"},
		{"-O3", "-O2", "-O3"},
		{"-Os", "-O2", "-Os"},
		{"-Oz", "-O2", "-Oz"},
	} {
		base := []string{"-target", "wasm32-unknown-emscripten", test.input, "-Wl,--lto-O3"}
		got := jsModuleHostFlags(base)
		if base[2] != test.input || got[2] != test.driver || got[3] != "-Wl,--lto-O3" {
			t.Errorf("%s: unexpected link flags %v (original %v)", test.input, got, base)
		}
		if !slices.Contains(got, "-sBINARYEN_EXTRA_PASSES=--pass-arg=asyncify-export-globals,"+test.binaryen) {
			t.Errorf("%s: missing Asyncify exports or Binaryen level in %v", test.input, got)
		}
	}
}
