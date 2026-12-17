package tinygogc

import "testing"

func TestAtomicHeadCache(t *testing.T) {
	var cache atomicHeadCache
	if cache.contains(0) || cache.contains(^uintptr(0)) {
		t.Fatal("empty slot matched a block")
	}
	cache.remember(0)
	if !cache.contains(0) || cache[atomicSlot(0)] != ^uintptr(0) {
		t.Fatal("block zero was not encoded")
	}
	const head = uintptr(12345)
	cache.remember(head)
	if cache[atomicSlot(head)] != ^head || !cache.contains(head) {
		t.Fatal("allocation head was not recorded")
	}
	if cache.contains(head + 1) {
		t.Fatal("interior block treated as a pointer-free allocation")
	}
	cache.forget(head)
	if cache.contains(head) {
		t.Fatal("a new pointerful allocation could inherit the old entry")
	}
}

func TestAtomicHeadCacheCollision(t *testing.T) {
	var cache atomicHeadCache
	const head = uintptr(12345)
	var other uintptr
	for atomicSlot(other) != atomicSlot(head) {
		other++
	}
	if head == other {
		t.Fatal("expected distinct heads")
	}
	cache.remember(head)
	cache.remember(other)
	if cache.contains(head) || !cache.contains(other) {
		t.Fatal("collision must revert the evicted object to conservative scanning")
	}
	cache.forget(head)
	if !cache.contains(other) {
		t.Fatal("freeing an evicted object discarded a different entry")
	}
	cache.forget(other)
	if cache != (atomicHeadCache{}) {
		t.Fatal("freed entries were not cleared")
	}
}
