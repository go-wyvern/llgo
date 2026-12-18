//go:build !wasm || llgo.lli

package tinygogc

// A browser can reject a geometric increase while hundreds of MiB are
// still available below the memory maximum. A retry is relative to the
// same end, as a failed memory.grow leaves linear memory unchanged.
// Try a bounded number of smaller increments, down to one MiB.
func retryWasmGrowth(growth uintptr) uintptr {
	const minGrowth = 1 << 20
	if growth <= minGrowth {
		return 0
	}
	growth /= 2
	if growth > 128<<20 {
		return 128 << 20
	}
	if growth < minGrowth {
		return minGrowth
	}
	return growth
}
