package wasmcontext

import "unsafe"

// Keep at most four cleared matching pairs for short-lived goroutines.
// The single-worker scheduler serializes all calls. Buffers remain explicitly
// rooted until the next Init takes ownership of the pair.
type stackPair struct {
	stack, asyncify unsafe.Pointer
}

type stackCache struct {
	pairs [4]stackPair
	n     int
	size  uintptr
}

func (p *stackCache) take(size uintptr) stackPair {
	if size == 0 {
		size = defaultStackSize
	}
	if p.n == 0 || size != p.size {
		return stackPair{}
	}
	p.n--
	pair := p.pairs[p.n]
	p.pairs[p.n] = stackPair{}
	return pair
}

func (p *stackCache) put(pair stackPair, size, asyncSize uintptr) bool {
	if p.n == len(p.pairs) || size < defaultStackSize || size > 512<<10 ||
		size%stackAlignment != 0 || size != asyncSize || (p.n > 0 && p.size != size) ||
		pair.stack == nil || pair.asyncify == nil {
		return false
	}
	p.size = size
	p.pairs[p.n] = pair
	p.n++
	return true
}
