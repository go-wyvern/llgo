//go:build !darwin || !arm64 || !cgo || ios || llgo

package interp_test

import (
	"errors"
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
	}
}
