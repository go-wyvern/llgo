//go:build js && wasm

package interp_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xgo-dev/llgo/interp"
)

func TestRunIRRejectsNativeAndCanceled(t *testing.T) {
	c := interp.NewContext()
	if _, err := c.RunIR([]byte("LLGOIR01")); err == nil || !strings.Contains(err.Error(), "native") {
		t.Fatalf("native image: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.RunContext = ctx
	if code, err := c.RunIR(nil); code != -1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %d, %v", code, err)
	}
	c.Target = interp.TargetJSWasm
	if _, err := c.CompileIR("main.go", []byte("package main; func main(){}")); !errors.Is(err, interp.ErrUnsupported) {
		t.Fatalf("compile in browser: %v", err)
	}
}

func TestBrowserCompileStrategies(t *testing.T) {
	c := interp.NewContext()
	src := []byte("package main; func main(){}")
	ir, err := c.Compile("main.go", src)
	if err != nil || len(ir) == 0 {
		t.Fatalf("auto: %d bytes, %v", len(ir), err)
	}
	c.Mode = interp.JIT
	if code, err := c.Compile("main.go", src); code != nil || !errors.Is(err, interp.ErrUnsupported) {
		t.Fatalf("unavailable JIT: %d bytes, %v", len(code), err)
	}
	// The standard Go WebAssembly test binary links neither LLGo backend.
	for _, image := range [][]byte{ir, []byte("\x00asm\x01\x00\x00\x00")} {
		if code, err := c.Run(image); code != 2 || !errors.Is(err, interp.ErrUnsupported) {
			t.Fatalf("missing backend: %d, %v", code, err)
		}
	}
}
