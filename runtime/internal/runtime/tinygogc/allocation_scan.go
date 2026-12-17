/*
 * Copyright (c) 2026 The XGo Authors (xgo.dev). All rights reserved.
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *     http://www.apache.org/licenses/LICENSE-2.0
 */

package tinygogc

import "unsafe"

const (
	stateBits          = 2
	blocksPerStateByte = 8 / stateBits
	blocksPerScanWord  = blocksPerStateByte * 8
)

// Each block uses two state bits; 00 is free. mask selects the low bit of
// every represented pair, for either one metadata byte or a complete word.
func occupiedStates(states, mask uint64) bool {
	return (states|states>>1)&mask == mask
}

func advanceAllocScan(index, end, cursor, step uintptr) uintptr {
	next := index + step
	if next > end {
		next = end
	}
	// The circular allocator detects a complete scan by revisiting its cursor.
	// A bulk skip must not jump over that checkpoint after wrapping around.
	if index < cursor && next > cursor {
		next = cursor
	}
	return next
}

// freeRunStep starts at a known free block. Only count whole, aligned
// metadata words within the allocation request, segment and scan cursor.
// Mixed words fall back to the ordinary single-block scan.
func freeRunStep(metadata unsafe.Pointer, offset, limit uintptr) uintptr {
	if offset%blocksPerStateByte != 0 {
		return 1
	}
	ptr := unsafe.Add(metadata, offset/blocksPerStateByte)
	if uintptr(ptr)%8 != 0 {
		return 1
	}
	var n uintptr
	for limit-n >= blocksPerScanWord && *(*uint64)(unsafe.Add(ptr, n/blocksPerStateByte)) == 0 {
		n += blocksPerScanWord
	}
	if n == 0 {
		return 1
	}
	return n
}

// fullStateRange returns the segment-relative blocks covered by complete
// metadata bytes inside [start, end). The edges share bytes with neighbors.
func fullStateRange(start, end uintptr) (uintptr, uintptr) {
	first := (start + blocksPerStateByte - 1) &^ (blocksPerStateByte - 1)
	last := end &^ (blocksPerStateByte - 1)
	if first >= last {
		return end, end
	}
	return first, last
}
