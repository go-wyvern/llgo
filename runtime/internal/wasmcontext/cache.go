package wasmcontext

import "unsafe"

// Keep one batch of short-lived goroutines across event callbacks. At
// 128 KiB per stack this holds 8 MiB, at the 1 MiB LLI default at most 64 MiB.
// The single-worker scheduler serializes all calls. Buffers remain explicitly
// rooted until the next Init takes ownership of the pair.
type stackPair struct {
	stack, asyncify unsafe.Pointer
}

const stackCacheSize = 32

type stackCache struct {
	pairs [stackCacheSize]stackPair
	sizes [stackCacheSize]uintptr
	n     int
}

func (p *stackCache) take(size uintptr) stackPair {
	if size == 0 {
		size = defaultStackSize
	}
	for i := p.n - 1; i >= 0; i-- {
		if p.sizes[i] == size {
			pair := p.pairs[i]
			p.n--
			p.pairs[i], p.sizes[i] = p.pairs[p.n], p.sizes[p.n]
			p.pairs[p.n], p.sizes[p.n] = stackPair{}, 0
			return pair
		}
	}
	return stackPair{}
}

// The aligned fiber size uniquely determines the Asyncify size. In the
// compiler profile a 512 KiB fiber has a 1 MiB unwind buffer.
func (p *stackCache) put(pair stackPair, size, asyncSize uintptr) bool {
	if p.n == len(p.pairs) || size == 0 || size > 512<<10 && size != defaultStackSize ||
		size%stackAlignment != 0 || asyncSize != asyncifyStackSize(size) ||
		pair.stack == nil || pair.asyncify == nil {
		return false
	}
	p.sizes[p.n] = size
	p.pairs[p.n] = pair
	p.n++
	return true
}

// contains accepts only an exact payload base. The scheduler clears both
// stacks before publishing the pair and removes it before either is used.
func (p *stackCache) contains(ptr unsafe.Pointer) bool {
	for i := 0; i < p.n; i++ {
		if ptr == p.pairs[i].stack || ptr == p.pairs[i].asyncify {
			return true
		}
	}
	return false
}
