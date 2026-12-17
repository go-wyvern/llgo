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
