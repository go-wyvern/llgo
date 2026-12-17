package wasmcontext

import "unsafe"

// Cache at most sixteen cleared pairs (16 MiB) for short-lived goroutines.
// The single-worker scheduler serializes all calls. Buffers remain explicitly
// rooted until the next Init takes ownership of the pair.
type stackPair struct {
	stack, asyncify unsafe.Pointer
}

type stackCache struct {
	pairs [16]stackPair
	sizes [16]uintptr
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

func (p *stackCache) put(pair stackPair, size, asyncSize uintptr) bool {
	if p.n == len(p.pairs) || size < defaultStackSize || size > 512<<10 ||
		size%stackAlignment != 0 || size != asyncSize ||
		pair.stack == nil || pair.asyncify == nil {
		return false
	}
	p.sizes[p.n] = size
	p.pairs[p.n] = pair
	p.n++
	return true
}
