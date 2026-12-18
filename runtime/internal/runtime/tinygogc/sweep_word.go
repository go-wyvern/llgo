package tinygogc

// deadSweepHeads counts object starts when all 16 blocks can be released
// together. Zero leaves the word to the existing sweep (including all tails).
// Wasm stores the earliest block in the least significant pair.
func deadSweepHeads(states uint32, freeCurrentObject bool) uint64 {
	const low = 0x55555555
	// Only 01 (unmarked head) and 10 (tail) have different bits. Reject
	// free blocks too, so the count includes only newly freed blocks.
	if (states^states>>1)&low != low {
		return 0
	}
	// A leading tail inherits its liveness from the preceding word.
	if !freeCurrentObject && states&1 == 0 {
		return 0
	}
	// Each low bit is now a head count for one block. Combine counts in
	// nibbles, then bytes, then sum the bytes without importing math/bits
	// into the bootstrap runtime.
	n := states & low
	n = n&0x33333333 + (n>>2)&0x33333333
	n = (n + n>>4) & 0x0f0f0f0f
	return uint64((n * 0x01010101) >> 24)
}
