//go:build darwin && (baremetal || !llgo.jit)

package runtime

func reportJITExit(int) {}
