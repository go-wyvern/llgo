package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestInterpreter(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "step")
	if err := generate("./testdata/smoke", prefix, false); err != nil {
		t.Fatal(err)
	}
	ir, err := os.ReadFile(prefix + ".ll")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(ir, []byte("call i32 @main.advance")) || !bytes.Contains(ir, []byte("phi i32")) {
		t.Fatal("fixture must exercise a call and loop-carried state")
	}
	for range 2 {
		err := interpret(prefix+".bc", func(step func(int32) int32) {
			for _, seed := range []int32{0, 1, 42, -1, 1<<31 - 1, -1 << 31, 42} {
				x := uint32(seed)
				for i := range uint32(256) {
					x ^= x << 13
					x ^= x >> 17
					x ^= x << 5
					x += i
				}
				if got := step(seed); got != int32(x) {
					t.Fatalf("Step(%d) = %d, want %d", seed, got, int32(x))
				}
			}
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
