package tinygogc

import "testing"

func TestDeadSweepHeads(t *testing.T) {
	check := func(states uint32, carry bool) {
		// Follow the scalar sweep one block at a time. Free blocks do not
		// change the carry, even in malformed sequences such as free, tail.
		var heads uint64
		freed := 0
		release := carry
		for w, i := states, 0; i < 16; i, w = i+1, w>>2 {
			switch w & 3 {
			case 1: // head
				heads++
				release = true
				fallthrough
			case 2: // tail
				if release {
					freed++
				}
			case 3: // mark
				release = false
			}
		}
		// A bulk release is valid only when it frees exactly the same
		// blocks, counts the same heads and continues releasing tails.
		got := deadSweepHeads(states, carry)
		if freed != 16 || !release {
			heads = 0
		}
		if got != heads {
			t.Fatalf("states=%08x carry=%t: got %d heads, want %d (cleared %d blocks)", states, carry, got, heads, freed)
		}
	}
	// Exhaust every word of heads and tails with either incoming state.
	// Replace each pair with a free block or a mark to check exclusions.
	for pattern := 0; pattern < 1<<16; pattern++ {
		var states uint32
		for i := 0; i < 16; i++ {
			bit := uint32(pattern>>i) & 1
			states |= (1 + bit) << (2 * i)
		}
		for _, carry := range []bool{false, true} {
			check(states, carry)
			for shift := 0; shift < 32; shift += 2 {
				check(states&^(3<<shift), carry)
				check(states|(3<<shift), carry)
			}
		}
	}
}
