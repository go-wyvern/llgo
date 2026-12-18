package jsimage

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
)

var badFunctions = errors.New("interp: unsupported Wasm function layout")

type symbol struct {
	module, name string
}

// Only the function signatures, imports, exports and code ranges of these
// already linked side modules participate in the update. Keep every index,
// table entry, relocation and data segment of the original module intact.
type functionImage struct {
	imports      []symbol
	globals      []symbol
	globalTypes  []uint16
	signatures   []string // indexed by function index, including imports
	exports      map[string]int
	code         []cursor // complete length-prefixed bodies, indexed without imports
	header, tail []byte
	memory       bool
}

func numeric(t uint64) bool { return t >= 0x7c && t <= 0x7f }

func readFunctions(image []byte) (*functionImage, error) {
	if !bytes.HasPrefix(image, []byte("\x00asm\x01\x00\x00\x00")) {
		return nil, badFunctions
	}
	m := &functionImage{exports: make(map[string]int)}
	var sections [13]cursor
	for p := cursor(image[8:]); len(p) > 0; {
		id := p.byte()
		before := len(image) - len(p)
		sec := p.take(p.number())
		if sec == nil {
			return nil, badFunctions
		}
		if id == 0 {
			continue
		}
		if id >= uint64(len(sections)) || sections[id] != nil {
			return nil, badFunctions
		}
		sections[id] = sec
		if id == 10 {
			m.header = image[:before]
			m.tail = p
		}
	}
	if sections[5] != nil { // private memories cannot share host addresses
		return nil, badFunctions
	}
	var types []string
	p := sections[1]
	for n := p.number(); n > 0; n-- {
		start := p
		if p.byte() != 0x60 {
			return nil, badFunctions
		}
		for range 2 { // parameters and results
			for k := p.number(); k > 0; k-- {
				if !numeric(p.byte()) {
					return nil, badFunctions
				}
			}
		}
		types = append(types, string(start[:len(start)-len(p)]))
	}
	addFunc := func(idx uint64) bool {
		if idx >= uint64(len(types)) {
			return false
		}
		m.signatures = append(m.signatures, types[idx])
		return true
	}
	if p = sections[2]; p != nil {
		for n := p.number(); n > 0; n-- {
			s := symbol{string(p.take(p.number())), string(p.take(p.number()))}
			switch kind := p.byte(); kind {
			case 0:
				if !addFunc(p.number()) {
					return nil, badFunctions
				}
				m.imports = append(m.imports, s)
			case 1, 2:
				if kind == 1 {
					if p.byte() != 0x70 || s != (symbol{"env", "__indirect_function_table"}) {
						return nil, badFunctions
					}
				} else {
					if m.memory || s != (symbol{"env", "memory"}) {
						return nil, badFunctions
					}
					m.memory = true
				}
				flags := p.number()
				if flags > 1 {
					return nil, badFunctions
				}
				p.number()
				if flags == 1 {
					p.number()
				}
			case 3:
				t, mut := p.byte(), p.byte()
				if !numeric(t) || mut > 1 {
					return nil, badFunctions
				}
				m.globals = append(m.globals, s)
				m.globalTypes = append(m.globalTypes, uint16(t<<8|mut))
			default:
				return nil, badFunctions
			}
		}
		if p == nil || len(p) != 0 {
			return nil, badFunctions
		}
	}
	p = sections[3]
	for n := p.number(); n > 0; n-- {
		if !addFunc(p.number()) {
			return nil, badFunctions
		}
	}
	p = sections[7]
	for n := p.number(); n > 0; n-- {
		name := string(p.take(p.number()))
		kind, index := p.byte(), p.number()
		if kind > 3 || p == nil {
			return nil, badFunctions
		}
		if kind == 0 {
			if _, dup := m.exports[name]; dup || index >= uint64(len(m.signatures)) {
				return nil, badFunctions
			}
			m.exports[name] = int(index)
		}
	}
	p = sections[10]
	count := p.number()
	if count != uint64(len(m.signatures)-len(m.imports)) {
		return nil, badFunctions
	}
	for range count {
		start := p
		if len(p.take(p.number())) == 0 {
			return nil, badFunctions
		}
		m.code = append(m.code, start[:len(start)-len(p)])
	}
	if len(p) != 0 {
		return nil, badFunctions
	}
	return m, nil
}

type functionLinks struct {
	base, patch        *functionImage
	functions, globals map[int]int
}

// Resolve by exact module and name. Import order and function type indices
// can differ even when the two modules have the same calling convention.
func findImport(list []symbol, s symbol) (int, bool) {
	i := slices.Index(list, s)
	return i, i >= 0 && !slices.Contains(list[i+1:], s)
}

func (l *functionLinks) resolve(op byte, idx int) (int, error) {
	if op == 0x10 {
		if id, ok := l.functions[idx]; ok {
			return id, nil
		}
		if idx < 0 || idx >= len(l.patch.imports) {
			return 0, badFunctions
		}
		s := l.patch.imports[idx]
		id, ok := findImport(l.base.imports, s)
		// Functions outside the rebuilt group are external declarations
		// while compiling the patch, but have a stable slot in the base.
		if s.module == "env" && strings.HasPrefix(s.name, "main.") {
			if local, exists := l.base.exports[s.name]; exists {
				if id >= 0 || local < len(l.base.imports) {
					return 0, badFunctions
				}
				id, ok = local, true
			}
		}
		if !ok || l.base.signatures[id] != l.patch.signatures[idx] {
			return 0, fmt.Errorf("interp: incompatible Wasm call %s.%s", s.module, s.name)
		}
		l.functions[idx] = id
		return id, nil
	}
	if idx < 0 || idx >= len(l.patch.globals) {
		return 0, badFunctions
	}
	if id, ok := l.globals[idx]; ok {
		return id, nil
	}
	s := l.patch.globals[idx]
	// A private data or table offset in the patch has no corresponding
	// address in the base. Only stable named references are transferable.
	if s.name == "__memory_base" || s.name == "__table_base" {
		return 0, badFunctions
	}
	id, ok := findImport(l.base.globals, s)
	if !ok || l.base.globalTypes[id] != l.patch.globalTypes[idx] {
		return 0, fmt.Errorf("interp: incompatible Wasm global %s.%s", s.module, s.name)
	}
	l.globals[idx] = id
	return id, nil
}

func skipSigned(p *cursor, max int) bool {
	for range max {
		if p.byte() < 128 {
			return true
		}
	}
	return false
}

// Walk only the replaced bodies. These are compiler-produced modules, not
// arbitrary Wasm input. Unknown instructions, especially ones which could
// reference other index spaces, force a full build. Do not inspect bytes
// inside constants, offsets, branch tables or local declarations as opcodes.
func (l *functionLinks) relocate(body cursor) ([]byte, error) {
	p := body
	p.number() // original body length
	span := p
	var out []byte
	for n := p.number(); n > 0; n-- {
		p.number()
		if !numeric(p.byte()) {
			return nil, badFunctions
		}
	}
	depth := 1
	for len(p) > 0 {
		op := p.byte()
		switch {
		case op == 0, op == 1, op == 5, op == 0xf, op == 0x1a, op == 0x1b, op >= 0x45 && op <= 0xc4:
		case op >= 2 && op <= 4:
			t := p.byte()
			if t != 0x40 && !numeric(t) {
				return nil, badFunctions
			} // type-index block
			depth++
		case op == 0xb:
			depth--
			if depth == 0 && len(p) != 0 {
				return nil, badFunctions
			}
		case op == 0xc, op == 0xd, op >= 0x20 && op <= 0x22:
			p.number()
		case op == 0xe:
			n := p.number()
			if n >= uint64(len(p)) {
				return nil, badFunctions
			}
			for range n + 1 {
				p.number()
			}
		case op == 0x10, op == 0x23, op == 0x24:
			out = append(out, span[:len(span)-len(p)]...)
			i := p.number()
			if p == nil {
				return nil, badFunctions
			}
			id, err := l.resolve(byte(op), int(i))
			if err != nil {
				return nil, err
			}
			out = binary.AppendUvarint(out, uint64(id))
			span = p
		case op >= 0x28 && op <= 0x3e:
			if !l.base.memory || !l.patch.memory || p.number() > 3 {
				return nil, badFunctions
			}
			p.number()
		case op == 0x41, op == 0x42:
			if !skipSigned(&p, 5<<uint(op-0x41)) {
				return nil, badFunctions
			}
		case op == 0x43, op == 0x44:
			p.take(4 << uint(op-0x43))
		case op == 0xfc:
			switch p.number() {
			case 0, 1, 2, 3, 4, 5, 6, 7: // saturating float conversions
			case 10: // memory.copy
				if !l.base.memory || !l.patch.memory || p.number() != 0 || p.number() != 0 {
					return nil, badFunctions
				}
			case 11: // memory.fill
				if !l.base.memory || !l.patch.memory || p.number() != 0 {
					return nil, badFunctions
				}
			default:
				return nil, badFunctions
			}
		default:
			return nil, fmt.Errorf("interp: unsupported Wasm opcode %#x in function patch", op)
		}
	}
	if p == nil || depth != 0 {
		return nil, badFunctions
	}
	return append(out, span...), nil
}

// ReplaceFunctions updates the listed exports in a fresh image. Both inputs
// must be linked LLGo side modules from the same host and ABI. A caller must
// fall back to a normal build on error. No index outside the replaced bodies
// changes, including addresses already held by tables or other functions.
func ReplaceFunctions(base, patch []byte, names []string) ([]byte, error) {
	if len(names) == 0 {
		return nil, badFunctions
	}
	b, err := readFunctions(base)
	if err != nil {
		return nil, err
	}
	p, err := readFunctions(patch)
	if err != nil {
		return nil, err
	}
	l := functionLinks{b, p, make(map[int]int), make(map[int]int)}
	requested := make(map[string]bool, len(names))
	for _, name := range names {
		requested[name] = true
		i, ok := b.exports[name]
		j, has := p.exports[name]
		if !ok || !has || i < len(b.imports) || j < len(p.imports) || b.signatures[i] != p.signatures[j] {
			return nil, fmt.Errorf("interp: incompatible Wasm export %s", name)
		}
		if _, dup := l.functions[j]; dup {
			return nil, badFunctions
		}
		for other, id := range b.exports {
			if id == i && other != name {
				return nil, badFunctions
			}
		}
		l.functions[j] = i
	}
	// A closure and its enclosing function share a private capture layout.
	// Rebuild the complete group or fall back if a closure has disappeared.
	for _, image := range []*functionImage{b, p} {
		for name := range image.exports {
			if root, _, nested := strings.Cut(name, "$"); nested && requested[root] && !requested[name] {
				return nil, badFunctions
			}
		}
	}
	for _, name := range names {
		i := b.exports[name] - len(b.imports)
		body, err := l.relocate(p.code[p.exports[name]-len(p.imports)])
		if err != nil {
			return nil, err
		}
		b.code[i] = append(binary.AppendUvarint(nil, uint64(len(body))), body...)
	}
	count := binary.AppendUvarint(nil, uint64(len(b.code)))
	size := len(count)
	for _, body := range b.code {
		size += len(body)
	}
	out := make([]byte, 0, len(b.header)+5+size+len(b.tail))
	out = append(out, b.header...)
	out = binary.AppendUvarint(out, uint64(size))
	out = append(out, count...)
	for _, body := range b.code {
		out = append(out, body...)
	}
	return append(out, b.tail...), nil
}
