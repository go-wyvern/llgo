package jsimage

import (
	"encoding/binary"
	"math"
)

// EditData writes word-sized numeric tables in an LLGo side module. The caller
// owns an isolated copy of a previous successful build with the same template.
// Accept only the linker layout we emit: one active segment at __memory_base,
// with exported data addresses given by immutable i32 offsets. Unknown layouts
// force a normal compilation. Never search instructions for matching literals.
func EditData(image []byte, names [2]string, values [2][]uint64) bool {
	layout, err := Layout(image)
	if err != nil || len(values[0])+len(values[1]) == 0 {
		return false
	}
	var imports, globals, exports, data cursor
	for p := cursor(image[8:]); len(p) != 0; {
		tag := p.byte()
		sec := p.take(p.number())
		if sec == nil {
			return false
		}
		switch tag {
		case 2:
			imports = sec
		case 6:
			globals = sec
		case 7:
			exports = sec
		case 11:
			data = sec
		}
	}
	ng, base, ok := dataImports(imports)
	if !ok || data.number() != 1 || data.number() != 0 || data.byte() != 0x23 || data.number() != base || data.byte() != 0x0b {
		return false
	}
	payload := data.take(data.number())
	if len(data) != 0 || len(payload) == 0 || uint64(len(payload)) > uint64(layout.Memory) {
		return false
	}

	// Global indices include imported globals. Internal memory addresses
	// are nonnegative, so unsigned decoding also gives the signed offset.
	offsets := []uint64{}
	for n := globals.number(); n > 0; n-- {
		if globals.byte() != 0x7f || globals.byte() != 0 || globals.byte() != 0x41 {
			return false
		}
		address := globals.number()
		if globals.byte() != 0x0b {
			return false
		}
		offsets = append(offsets, address)
	}
	var slots [2][]byte
	var starts [2]uint64
	for n := exports.number(); n > 0; n-- {
		s := exports.take(exports.number())
		kind, idx := exports.byte(), exports.number()
		if s == nil || idx > 0xffffffff {
			return false
		}
		for k, name := range names {
			if string(s) != name || len(values[k]) == 0 {
				continue
			}
			if kind != 3 || idx-ng >= uint64(len(offsets)) || slots[k] != nil {
				return false
			}
			off := offsets[idx-ng]
			end := off + uint64(len(values[k]))*8
			if off%8 != 0 || end+8 > uint64(len(payload)) {
				return false
			}
			// The final word carries the number of values in the table.
			length := uint64(len(values[k]))
			if k == 1 {
				length = math.Float64bits(float64(length))
			}
			if binary.LittleEndian.Uint64(payload[end:]) != length {
				return false
			}
			other := 1 - k
			if slots[other] != nil && off < starts[other]+uint64(len(slots[other]))+8 && starts[other] < end+8 {
				return false
			}
			starts[k], slots[k] = off, payload[off:end]
		}
	}
	for k, words := range values {
		if len(slots[k])/8 != len(words) {
			return false
		}
	}
	for k, words := range values {
		for j, bits := range words {
			binary.LittleEndian.PutUint64(slots[k][j*8:], bits)
		}
	}
	return true
}

func (p *cursor) byte() uint64 {
	if len(*p) == 0 {
		return 256
	}
	b := (*p)[0]
	*p = (*p)[1:]
	return uint64(b)
}

func dataImports(p cursor) (count, base uint64, ok bool) {
	for n := p.number(); n > 0; n-- {
		mod := p.take(p.number())
		name := p.take(p.number())
		kind := p.byte()
		switch kind {
		case 0:
			p.number() // function
		case 1, 2: // wasm32 table or memory
			if kind == 1 && p.byte() != 0x70 {
				return 0, 0, false
			}
			flags := p.number()
			if flags > 1 {
				return 0, 0, false
			}
			p.number()
			if flags == 1 {
				p.number()
			}
		case 3:
			typ, mut := p.byte(), p.byte()
			if string(mod) == "env" && string(name) == "__memory_base" && typ == 0x7f && mut == 0 {
				base, ok = count, true
			}
			count++
		case 4: // tag
			p.number()
			p.number()
		default:
			return 0, 0, false
		}
	}
	return count, base, ok && len(p) == 0
}
