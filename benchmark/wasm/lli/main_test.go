package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestInterpreter(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "step")
	if err := generate("./testdata/smoke", prefix, false, false); err != nil {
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

func TestParticleKernels(t *testing.T) {
	for _, tt := range []struct {
		name string
		want [4]int32
	}{
		{"sand", [4]int32{-396654692, 1382999673, -1017171869, -939482626}},
		{"materials", [4]int32{-508532640, 189339461, 1269130639, -677973574}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			prefix := filepath.Join(t.TempDir(), "kernel")
			if err := generate("./testdata/"+tt.name, prefix, false, true); err != nil {
				t.Fatal(err)
			}
			err := interpret(prefix+".bc", func(step func(int32) int32) {
				for i, seed := range []int32{0, 42, 30746682, -1} {
					if got := step(seed); got != tt.want[i] {
						t.Fatalf("Step(%d) = %d, want %d", seed, got, tt.want[i])
					}
				}
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
