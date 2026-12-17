package tinygogc

// Large byte buffers (for example a loaded module) contain many words that
// look like interior pointers. Remember only the exact heads of allocations
// the compiler identified as pointer-free. An eviction just restores normal
// conservative scanning. No metadata is allocated while collecting.
const AtomicMinSize = 64 << 10

type atomicHeadCache [64]uintptr

// Mix high bits into the index: large buffers often start on page boundaries.
func atomicSlot(head uintptr) uint32 { return (uint32(head) * 2654435769) >> 26 }

func (c *atomicHeadCache) remember(head uintptr) {
	// Complement the index to avoid retaining heap objects through the cache.
	c[atomicSlot(head)] = ^head
}

func (c *atomicHeadCache) contains(head uintptr) bool {
	key := c[atomicSlot(head)]
	return key != 0 && key == ^head
}

func (c *atomicHeadCache) forget(head uintptr) {
	if c.contains(head) {
		c[atomicSlot(head)] = 0
	}
}
