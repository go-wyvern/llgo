// This isolated module lets the benchmark run the same Go source under ixgo.
package main

import "github.com/goplus/ixgo"

var vm *ixgo.Interp

func load(src string) {
	ctx := ixgo.NewContext(ixgo.SupportMultipleInterp | ixgo.EnableCachedReg)
	var err error
	vm, err = ctx.LoadInterp("kernel.go", src)
	if err != nil {
		panic(err)
	}
	if err = vm.RunInit(); err != nil {
		panic(err)
	}
}

//go:wasmexport step
func step(seed int32) int32 {
	value, err := vm.RunFunc("Step", seed)
	if err != nil {
		panic(err)
	}
	return value.(int32)
}
