package jsimage

import (
	"bytes"
	"crypto/sha256"
	"strings"
	"testing"
)

const module = "\x00asm\x01\x00\x00\x00"

func withChecksum(payload string) []byte {
	sum := sha256.Sum256([]byte(payload))
	return append([]byte(payload), sum[:]...)
}

func TestImage(t *testing.T) {
	const factory = "()=>0"
	image, err := Encode([]byte(module), []byte(factory))
	if err != nil {
		t.Fatal(err)
	}
	want := withChecksum("LLGOWM01\x08\x00\x00\x00\x05\x00\x00\x00" + module + factory)
	if !bytes.Equal(image, want) {
		t.Fatalf("wrong v1 encoding: %x", image)
	}
	w, f, err := Decode(image)
	if err != nil || string(w) != module || string(f) != factory {
		t.Fatalf("Decode = %x, %q, %v", w, f, err)
	}
	if &w[0] != &image[16] || &f[0] != &image[24] || cap(w) != len(w) || cap(f) != len(f) {
		t.Fatal("expected bounded views into the image")
	}
	for i := range image {
		if _, _, err := Decode(image[:i]); err == nil {
			t.Fatalf("accepted truncation at byte %d", i)
		}
	}
	image[24] ^= 1
	if _, _, err := Decode(image); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("corrupt factory: %v", err)
	}
}

func TestInvalidImage(t *testing.T) {
	if _, _, err := Decode([]byte("LLGOIR01")); err == nil || !strings.Contains(err.Error(), "native") {
		t.Fatalf("native image: %v", err)
	}
	const badModule = "\x00asm\x02\x00\x00\x00"
	for _, tc := range []struct{ wasm, factory string }{{"", "x"}, {badModule, "x"}, {module, ""}, {module, " \n"}} {
		if _, err := Encode([]byte(tc.wasm), []byte(tc.factory)); err == nil {
			t.Errorf("accepted invalid inputs: %q", tc)
		}
	}
	// Keep the checksum valid to exercise structural checks independently.
	for name, payload := range map[string]string{
		"version":       "LLGOWM02\x08\x00\x00\x00\x01\x00\x00\x00" + module + "x",
		"module":        "LLGOWM01\x08\x00\x00\x00\x01\x00\x00\x00" + badModule + "x",
		"empty factory": "LLGOWM01\x08\x00\x00\x00\x00\x00\x00\x00" + module,
		"trailing data": "LLGOWM01\x08\x00\x00\x00\x01\x00\x00\x00" + module + "xx",
		"uint32 wrap":   "LLGOWM01\xff\xff\xff\xff\x0a\x00\x00\x00" + module + "x",
	} {
		if _, _, err := Decode(withChecksum(payload)); err == nil {
			t.Errorf("accepted bad %s", name)
		}
	}
}
