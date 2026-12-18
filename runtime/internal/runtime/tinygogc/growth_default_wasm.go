//go:build wasm && !llgo.lli

package tinygogc

func retryWasmGrowth(uintptr) uintptr { return 0 }
