package abi

import (
	"testing"

	"github.com/xgo-dev/llvm"
)

func TestWasmIndirectReceiverLayout(t *testing.T) {
	ctx := llvm.NewContext()
	defer ctx.Dispose()
	ptr := llvm.PointerType(ctx.Int8Type(), 0)
	empty := llvm.ArrayType(ctx.Int64Type(), 0)
	wide := ctx.StructType([]llvm.Type{ptr, ctx.Int32Type()}, false)
	for _, tc := range []struct {
		name   string
		fields []llvm.Type
		want   bool
	}{
		{"empty", []llvm.Type{empty}, false},
		{"single pointer", []llvm.Type{empty, ptr}, false},
		{"wide J32 slot", []llvm.Type{wide, empty}, true},
		{"pointer array", []llvm.Type{llvm.ArrayType(ptr, 2)}, true},
	} {
		if got := WasmIndirect(ctx.StructType(tc.fields, false)); got != tc.want {
			t.Errorf("%s: indirect = %v, want %v", tc.name, got, tc.want)
		}
	}
}
