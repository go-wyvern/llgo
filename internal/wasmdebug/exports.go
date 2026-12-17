package wasmdebug

import "errors"

// GlobalExports returns the names of the exported globals in a core Wasm
// module. wasm-ld represents exported data symbols as address globals.
func GlobalExports(module []byte) (map[string]bool, error) {
	sections, err := parse(module)
	if err != nil {
		return nil, err
	}
	globals := make(map[string]bool)
	for _, s := range sections {
		if s.id != 7 {
			continue
		}
		off := 0
		n, err := readULEB32(s.content, &off)
		if err != nil {
			return nil, err
		}
		for ; n > 0; n-- {
			name, err := readName(s.content, &off)
			if err != nil {
				return nil, err
			}
			if off >= len(s.content) {
				return nil, errors.New("truncated WebAssembly export")
			}
			kind := s.content[off]
			off++
			if _, err := readULEB32(s.content, &off); err != nil {
				return nil, err
			}
			if kind == 3 {
				globals[name] = true
			}
		}
		if off != len(s.content) {
			return nil, errors.New("trailing data in WebAssembly exports")
		}
	}
	return globals, nil
}
