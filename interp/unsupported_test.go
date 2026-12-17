//go:build !darwin || !arm64 || !cgo || ios || llgo

package interp_test

import (
	"errors"
	"runtime"
	"testing"

	"github.com/xgo-dev/llgo/interp"
)

func TestPortableLoad(t *testing.T) {
	ctx := interp.NewContext()
	for _, source := range []string{"package main; func main() {}", "package main; func main(){println(42)}"} {
		pkg, err := ctx.LoadFile("main.go", source)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = ctx.NewInterp(pkg); !errors.Is(err, interp.ErrUnsupported) {
			t.Fatalf("unsupported backend: %v", err)
		}
		if ir, err := ctx.CompileIR("main.go", []byte(source)); ir != nil || !errors.Is(err, interp.ErrUnsupported) {
			t.Fatalf("CompileIR: %d bytes, %v", len(ir), err)
		}
	}
	_, err := ctx.RunIR([]byte("image"))
	if runtime.GOOS == "js" && runtime.GOARCH == "wasm" {
		if err == nil || errors.Is(err, interp.ErrUnsupported) {
			t.Fatalf("invalid browser image: %v", err)
		}
	} else if !errors.Is(err, interp.ErrUnsupported) {
		t.Fatalf("RunIR: %v", err)
	}
}
