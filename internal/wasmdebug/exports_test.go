package wasmdebug

import "testing"

func TestGlobalExports(t *testing.T) {
	m := []byte("\x00asm\x01\x00\x00\x00\x07\x09\x02\x01f\x00\x00\x01g\x03\x01")
	got, err := GlobalExports(m)
	if err != nil || len(got) != 1 || !got["g"] {
		t.Fatalf("globals: %v, %v", got, err)
	}
	for i := 11; i < len(m); i++ {
		b := append([]byte(nil), m[:i]...)
		b[9] = byte(i - 10)
		if _, err := GlobalExports(b); err == nil {
			t.Fatalf("accepted truncation at %d", i)
		}
	}
}
