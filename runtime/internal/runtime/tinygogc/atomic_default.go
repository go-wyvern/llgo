//go:build !llgo || (!llgo.dylink && !llgo.lli) || !js || !wasm || !llgo.wasm.gc.linear || llgo.wasm.workers || nogc || baremetal

package tinygogc

const trackAtomicHeads = false

func clearInterfaceBoxes() {}

var markWork [0]uintptr

func stackScanEnd(_, end uintptr) uintptr { return end }
