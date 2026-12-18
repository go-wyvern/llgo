package interp

import (
	"fmt"
	"math"
	"reflect"
	"unsafe"
)

// A session keeps the backing arrays alive while LLVM uses their addresses.
// Only interpreted code reads and writes these scalar slots. Go resolves
// variadic vectors by their registered base instead of chasing a guest pointer.
type lliVector []uint64

func (s *lliSession) alloc(n uint64) uint64 {
	if n == 0 || n > 1<<20 {
		panic("invalid LLI slot count")
	}
	if s.slots == nil {
		s.slots = make(map[uint64]lliVector)
	}
	v := make(lliVector, n)
	addr := uint64(uintptr(unsafe.Pointer(&v[0])))
	s.slots[addr] = v
	return addr
}

func (s *lliSession) vector(addr, n uint64) uint64 {
	v, ok := s.slots[addr]
	if !ok || uint64(len(v)) != n {
		panic("invalid LLI variadic vector")
	}
	return s.hold(reflect.ValueOf(v))
}

func (s *lliSession) box(kind string, word uint64) uint64 {
	var v any
	switch kind {
	case "bool":
		v = word != 0
	case "int":
		v = int(word)
	case "int8":
		v = int8(word)
	case "int16":
		v = int16(word)
	case "int32", "rune":
		v = int32(word)
	case "int64":
		v = int64(word)
	case "uint":
		v = uint(word)
	case "uint8", "byte":
		v = uint8(word)
	case "uint16":
		v = uint16(word)
	case "uint32":
		v = uint32(word)
	case "uint64":
		v = word
	case "uintptr":
		v = uintptr(word)
	case "float64":
		v = math.Float64frombits(word)
	default:
		panic(fmt.Sprintf("unsupported LLI boxed type %s", kind))
	}
	// Keep a bounded cache for repeated numeric literals in interface calls.
	if id := s.scalars[v]; id != 0 {
		return id
	}
	id := s.hold(reflect.ValueOf(v))
	if s.scalars == nil {
		s.scalars = make(map[any]uint64)
	}
	if len(s.scalars) < 4096 {
		s.scalars[v] = id
	}
	return id
}
