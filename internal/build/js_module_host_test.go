package build

import "testing"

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
