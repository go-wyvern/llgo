//go:build !wasm || llgo.lli

package tinygogc

import "testing"

func TestRetryWasmGrowth(t *testing.T) {
	// In a browser host the first request exceeded a 2 GiB limit even
	// though the current end was only slightly over 1 GiB.
	const current, rejected = uintptr(1090912256), uintptr(2168848384)
	next := retryWasmGrowth(rejected - current)
	if next == 0 || next > 128<<20 || current+next >= 1<<31 {
		t.Fatalf("retry increment = %d", next)
	}
	for _, original := range []uintptr{0, 1, 1<<20 - 1, 1 << 20, 1<<20 + 1, 3 << 20, rejected - current, ^uintptr(0)} {
		size := original
		for attempt := 0; ; attempt++ {
			n := retryWasmGrowth(size)
			if n == 0 {
				if size > 1<<20 {
					t.Fatalf("stopped early at %d", size)
				}
				break
			}
			if n < 1<<20 || n >= size || n > 128<<20 || attempt > 8 {
				t.Fatalf("bad retry sequence starting at %d, %d -> %d", original, size, n)
			}
			size = n
		}
	}
}
