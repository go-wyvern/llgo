/*
 * Copyright (c) 2026 The XGo Authors (xgo.dev). All rights reserved.
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *     http://www.apache.org/licenses/LICENSE-2.0
 */

package tinygogc

import (
	"testing"
	"unsafe"
)

func TestOccupiedStates(t *testing.T) {
	for states := uint64(0); states < 256; states++ {
		want := true
		for block := 0; block < 4; block++ {
			if states>>(2*block)&3 == 0 {
				want = false
			}
		}
		if got := occupiedStates(states, 0x55); got != want {
			t.Fatalf("states %02x: got %v, want %v", states, got, want)
		}
	}
	const mask = uint64(0x5555555555555555)
	for _, state := range []uint64{1, 2, 3} {
		states := state * mask
		if !occupiedStates(states, mask) {
			t.Fatalf("occupied word %x classified as free", states)
		}
		for block := 0; block < 32; block++ {
			if occupiedStates(states&^(3<<(2*block)), mask) {
				t.Fatalf("free block %d skipped in word %x", block, states)
			}
		}
	}
}

func TestAllocScanRevisitsEveryCursor(t *testing.T) {
	// Partial metadata words and unaligned cursors must still terminate a
	// complete scan of an occupied arena, rather than skipping GC forever.
	for end := uintptr(1); end < 70; end++ {
		for cursor := uintptr(0); cursor < end; cursor++ {
			for _, step := range []uintptr{1, 4, 32} {
				index := cursor
				for scans := uintptr(0); ; scans++ {
					if scans > end+1 {
						t.Fatalf("scan skipped cursor %d in arena %d, step %d", cursor, end, step)
					}
					index = advanceAllocScan(index, end, cursor, step)
					if index == end {
						index = 0
					}
					if index == cursor {
						break
					}
				}
			}
		}
	}
}

func TestFreeRunStep(t *testing.T) {
	var states [4]uint64
	meta := unsafe.Pointer(&states[0])
	for _, tc := range []struct {
		offset, end, cursor, need, want uintptr
	}{
		{0, 128, 0, 128, 128},
		{0, 128, 64, 128, 64}, // revisit the cursor
		{0, 128, 27, 128, 1},
		{0, 87, 0, 128, 64}, // segment boundary
		{0, 128, 0, 33, 32}, // request boundary
		{32, 128, 0, 31, 1},
		{32, 128, 0, 96, 96},
		{33, 128, 0, 95, 1}, // partial byte
		{36, 128, 0, 92, 1}, // unaligned word
	} {
		limit := advanceAllocScan(tc.offset, tc.end, tc.cursor, tc.need)
		if got := freeRunStep(meta, tc.offset, limit-tc.offset); got != tc.want {
			t.Fatalf("%+v: step %d", tc, got)
		}
	}
	for i := range states {
		for bit := uint(0); bit < 64; bit++ {
			states[i] = uint64(1) << bit
			want := uintptr(i) * blocksPerScanWord
			if i == 0 {
				want = 1
			}
			if got := freeRunStep(meta, 0, 128); got != want {
				t.Fatalf("word %d, bit %d: step %d, want %d", i, bit, got, want)
			}
		}
		states[i] = 0
	}
}

func TestFullStateRange(t *testing.T) {
	for start := uintptr(0); start < 36; start++ {
		for end := start; end <= start+70; end++ {
			first, last := fullStateRange(start, end)
			if first < start || last < first || last > end {
				t.Fatalf("[%d,%d) returned [%d,%d)", start, end, first, last)
			}
			for i := start; i < end; i++ {
				byteStart := i - i%blocksPerStateByte
				want := byteStart >= start && byteStart+blocksPerStateByte <= end
				if (first <= i && i < last) != want {
					t.Fatalf("[%d,%d) block %d: incorrect bulk range [%d,%d)", start, end, i, first, last)
				}
			}
		}
	}
}
