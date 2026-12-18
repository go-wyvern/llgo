/*
 * Copyright (c) 2026 The XGo Authors (xgo.dev). All rights reserved.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package wasmcontext

import (
	"testing"
	"unsafe"
)

func TestStorageLifecycle(t *testing.T) {
	var allocated []uintptr
	var freed []unsafe.Pointer
	buffers := make([][]byte, 0, 2)
	alloc := func(size uintptr) unsafe.Pointer {
		allocated = append(allocated, size)
		buf := make([]byte, size)
		buffers = append(buffers, buf)
		return unsafe.Pointer(&buf[0])
	}
	free := func(ptr unsafe.Pointer) {
		freed = append(freed, ptr)
	}

	stack, stackSize, asyncify, asyncifySize, ok := allocStorage(defaultStackSize+1, alloc, free)
	if !ok {
		t.Fatal("init failed")
	}
	wantSize := defaultStackSize + stackAlignment
	if len(allocated) != 2 || allocated[0] != wantSize || allocated[1] != wantSize {
		t.Fatalf("allocated sizes = %v, want [%d %d]", allocated, wantSize, wantSize)
	}
	if stackSize != wantSize || asyncifySize != wantSize {
		t.Fatalf("returned sizes = %d/%d, want %d/%d", stackSize, asyncifySize, wantSize, wantSize)
	}

	freeStorage(stack, asyncify, free)
	if len(freed) != 2 || freed[0] != stack || freed[1] != asyncify {
		t.Fatalf("freed pointers = %v, want [%p %p]", freed, stack, asyncify)
	}
}

func TestStorageInitFailure(t *testing.T) {
	buf := make([]byte, defaultStackSize)
	stack := unsafe.Pointer(&buf[0])
	for _, failAt := range []int{1, 2} {
		allocations := 0
		alloc := func(uintptr) unsafe.Pointer {
			allocations++
			if allocations == failAt {
				return nil
			}
			return stack
		}
		var freed unsafe.Pointer

		stackResult, _, asyncifyResult, _, ok := allocStorage(0, alloc, func(ptr unsafe.Pointer) { freed = ptr })
		if ok {
			t.Fatalf("allocation %d failure succeeded", failAt)
		}
		wantFreed := unsafe.Pointer(nil)
		if failAt == 2 {
			wantFreed = stack
		}
		if freed != wantFreed {
			t.Fatalf("allocation %d freed pointer = %p, want %p", failAt, freed, wantFreed)
		}
		if stackResult != nil || asyncifyResult != nil {
			t.Fatalf("allocation %d failure returned storage", failAt)
		}
	}
}

func TestStorageDefaultSize(t *testing.T) {
	var sizes []uintptr
	buffers := make([][]byte, 0, 2)
	stack, stackSize, asyncify, asyncifySize, ok := allocStorage(0, func(size uintptr) unsafe.Pointer {
		sizes = append(sizes, size)
		buf := make([]byte, size)
		buffers = append(buffers, buf)
		return unsafe.Pointer(&buf[0])
	}, func(unsafe.Pointer) {})
	if !ok {
		t.Fatal("init failed")
	}
	if stackSize != defaultStackSize || asyncifySize != defaultAsyncifyStackSize {
		t.Fatalf("default sizes = %d/%d", stackSize, asyncifySize)
	}
	if len(sizes) != 2 || sizes[0] != defaultStackSize || sizes[1] != defaultAsyncifyStackSize {
		t.Fatalf("requested sizes = %v", sizes)
	}
	freeStorage(stack, asyncify, func(unsafe.Pointer) {})
}

func TestStackCache(t *testing.T) {
	var pool stackCache
	pairs := make([]stackPair, len(pool.pairs))
	for i := range pairs {
		pair := stackPair{unsafe.Pointer(new(byte)), unsafe.Pointer(new(byte))}
		pairs[i] = pair
		if !pool.put(pair, defaultStackSize, defaultAsyncifyStackSize) {
			t.Fatal("rejected default-size pair")
		}
	}
	if pool.put(pairs[0], defaultStackSize, defaultAsyncifyStackSize) {
		t.Fatal("cache exceeded bound")
	}
	if pool.take(defaultStackSize+1) != (stackPair{}) {
		t.Fatal("custom stack used cache")
	}
	for i := range pairs {
		size := uintptr(0)
		if i%2 != 0 {
			size = defaultStackSize
		}
		if got := pool.take(size); got != pairs[len(pairs)-i-1] {
			t.Fatal("unexpected or duplicated stack pair")
		}
		if pool.pairs[pool.n] != (stackPair{}) {
			t.Fatal("active buffers still referenced by cache")
		}
	}
	if pool.take(0) != (stackPair{}) || pool.put(stackPair{}, defaultStackSize, defaultAsyncifyStackSize) ||
		pool.put(pairs[0], defaultStackSize+1, defaultAsyncifyStackSize) || pool.put(pairs[0], defaultStackSize, defaultAsyncifyStackSize+1) {
		t.Fatal("accepted empty or mismatched pair")
	}
}

func TestStackCacheCustomSize(t *testing.T) {
	var pool stackCache
	pair := stackPair{unsafe.Pointer(new(byte)), unsafe.Pointer(new(byte))}
	const size = 512 << 10
	if !pool.put(pair, size, asyncifyStackSize(size)) || pool.take(0) != (stackPair{}) || pool.take(size) != pair {
		t.Fatal("lost custom-sized stack or mixed sizes")
	}
	if pool.put(pair, 4*size, 4*size) || pool.put(pair, size, asyncifyStackSize(size)-stackAlignment) {
		t.Fatal("accepted an oversized or mismatched pair")
	}
	if !pool.put(pair, defaultStackSize, defaultAsyncifyStackSize) || pool.take(0) != pair {
		t.Fatal("did not reset the empty pool")
	}
}

func TestStackCacheSmallerFiber(t *testing.T) {
	// Model a custom 512 KiB fiber on the 1 MiB compiler profile, also
	// exercising the same ratio on the smaller native test profile.
	const size = defaultStackSize / 2
	stack, fiberSize, asyncify, unwindSize, ok := allocStorage(size, func(size uintptr) unsafe.Pointer {
		return unsafe.Pointer(&make([]byte, size)[0])
	}, func(unsafe.Pointer) {})
	if !ok || fiberSize != size || unwindSize != defaultAsyncifyStackSize {
		t.Fatalf("unexpected sizes %d/%d", fiberSize, unwindSize)
	}
	var pool stackCache
	pair := stackPair{stack, asyncify}
	if pool.put(pair, size, size) || pool.put(pair, 0, unwindSize) {
		t.Fatal("accepted a truncated unwind buffer or zero-sized fiber")
	}
	if !pool.put(pair, size, unwindSize) || pool.take(0) != (stackPair{}) || pool.take(size) != pair {
		t.Fatal("failed to reuse a smaller fiber with its full unwind buffer")
	}
	if asyncifyStackSize(size) != unwindSize {
		t.Fatal("cached pair lost its unwind capacity")
	}
}

func TestStackCacheMixedSizes(t *testing.T) {
	var pool stackCache
	a := stackPair{unsafe.Pointer(new(byte)), unsafe.Pointer(new(byte))}
	b := stackPair{unsafe.Pointer(new(byte)), unsafe.Pointer(new(byte))}
	if !pool.put(a, defaultStackSize, defaultStackSize) || !pool.put(b, 512<<10, asyncifyStackSize(512<<10)) {
		t.Fatal("mixed-size stack cache rejected a pair")
	}
	if pool.take(0) != a || pool.take(0) != (stackPair{}) || pool.take(512<<10) != b || pool != (stackCache{}) {
		t.Fatal("wrong sized stack or retained reference")
	}
}

func TestCachedStackScanExclusions(t *testing.T) {
	var cache stackCache
	stack := new([2]byte)
	a := stackPair{unsafe.Pointer(&stack[0]), unsafe.Pointer(new(byte))}
	b := stackPair{unsafe.Pointer(new(byte)), unsafe.Pointer(new(byte))}
	if !cache.put(a, 512<<10, asyncifyStackSize(512<<10)) || !cache.put(b, defaultStackSize, defaultStackSize) {
		t.Fatal("cache rejected a cleared stack pair")
	}
	if cache.contains(nil) || cache.contains(unsafe.Pointer(&stack[1])) || !cache.contains(a.stack) || !cache.contains(a.asyncify) {
		t.Fatal("only exact idle stack bases should be excluded")
	}
	if cache.take(512<<10) != a || cache.contains(a.stack) || cache.contains(a.asyncify) {
		t.Fatal("reactivated stack is still excluded from scanning")
	}
	if !cache.contains(b.stack) || !cache.contains(b.asyncify) || cache.take(0) != b || cache.contains(b.asyncify) {
		t.Fatal("incorrect exclusion after removing a non-last pair")
	}
}
