package jsimage

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// ModuleLayout describes wasm-ld's dylink.0 memory and table reservations.
// Alignments here are in bytes or slots, not log2 as in the wire format.
type ModuleLayout struct{ Memory, MemoryAlign, Table, TableAlign uint32 }

var badLayout = errors.New("interp: invalid Wasm dynamic module layout")

type cursor []byte

func (p *cursor) take(n uint64) cursor {
	if n > uint64(len(*p)) {
		*p = nil
		return nil
	}
	b := (*p)[:n]
	*p = (*p)[n:]
	return b
}
func (p *cursor) number() uint64 {
	n, k := binary.Uvarint(*p)
	if k <= 0 || k > 5 || n > 0xffffffff {
		*p = nil
		return 1 << 32
	}
	*p = (*p)[k:]
	return n
}

// Layout accepts the single-memory wasm32 ABI used by TargetJSModule. Limit
// reservations before allocating host storage, even for a corrupt artifact.
func Layout(image []byte) (ModuleLayout, error) {
	p := cursor(image)
	if !bytes.Equal(p.take(9), []byte("\x00asm\x01\x00\x00\x00\x00")) {
		return ModuleLayout{}, badLayout
	}
	s := p.take(p.number())
	if string(s.take(s.number())) != "dylink.0" || s.number() != 1 {
		return ModuleLayout{}, badLayout
	}
	m := s.take(s.number())
	size, a, slots, b := m.number(), m.number(), m.number(), m.number()
	if len(m) != 0 || size > 1<<28 || slots > 1<<20 || a > 20 || b > 16 {
		return ModuleLayout{}, badLayout
	}
	return ModuleLayout{uint32(size), 1 << a, uint32(slots), 1 << b}, nil
}
