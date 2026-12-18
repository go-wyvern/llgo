package wasmdebug

import (
	"errors"
	"slices"
	"strings"
)

// NonSuspendingExports returns sorted names of proven leaf functions in
// a validated LLGo Wasm host. Only imports resolved to this exact host can
// use these names to skip Asyncify. A re-exported import has no local body
// and can never serve as evidence.
func NonSuspendingExports(module []byte) ([]string, error) {
	sections, err := parse(module)
	if err != nil {
		return nil, err
	}
	var imports, functions uint32
	var names []string
	exports := make(map[uint32][]string)
	var last byte
	for _, s := range sections {
		if s.id != 2 && s.id != 3 && s.id != 7 && s.id != 10 {
			continue
		}
		if s.id <= last {
			return nil, errors.New("duplicate or unordered WebAssembly section")
		}
		last = s.id
		raw, off := s.content, 0
		n, err := readULEB32(raw, &off)
		if err != nil {
			return nil, err
		}
		switch s.id {
		case 2: // LLGo hosts import functions only. Never guess an index base.
			for range n {
				if _, err := readName(raw, &off); err != nil {
					return nil, err
				}
				if _, err := readName(raw, &off); err != nil {
					return nil, err
				}
				if off == len(raw) {
					return nil, errors.New("truncated WebAssembly import")
				}
				if raw[off] != 0 {
					return nil, nil
				}
				off++
				if _, err := readULEB32(raw, &off); err != nil {
					return nil, err
				}
			}
			imports = n
		case 3:
			functions = n
			for range n {
				if _, err := readULEB32(raw, &off); err != nil {
					return nil, err
				}
			}
		case 7:
			for range n {
				name, err := readName(raw, &off)
				if err != nil {
					return nil, err
				}
				if off == len(raw) {
					return nil, errors.New("truncated WebAssembly export")
				}
				kind := raw[off]
				off++
				index, err := readULEB32(raw, &off)
				if err != nil {
					return nil, err
				}
				if kind != 0 || index < imports || index-imports >= functions || name == "" {
					continue
				}
				i := index - imports
				// Exclude every alias of an Asyncify entry.
				if strings.Contains(strings.ToLower(name), "asyncify") {
					exports[i] = nil
				} else if list, seen := exports[i]; !seen || list != nil {
					exports[i] = append(list, name)
				}
			}
		case 10:
			if n != functions {
				return nil, errors.New("WebAssembly function and code counts differ")
			}
			for i := range n {
				size, err := readULEB32(raw, &off)
				if err != nil || uint64(size) > uint64(len(raw)-off) {
					return nil, errors.New("truncated WebAssembly function body")
				}
				end := off + int(size)
				if list := exports[i]; len(list) != 0 && nonSuspendingLeaf(raw[off:end]) {
					names = append(names, list...)
				}
				off = end
			}
		}
		if off != len(raw) {
			return nil, errors.New("trailing WebAssembly section bytes")
		}
	}
	slices.Sort(names)
	return names, nil
}

// Accept only known instructions that cannot call out or control Asyncify.
// Decode immediates: e.g. an i32.load at offset 16 contains the call byte.
// Unknown opcodes, exceptions, indirect calls, reference operations and
// global writes (including the Asyncify state machine) all fail closed.
func nonSuspendingLeaf(body []byte) bool {
	off := 0
	u32 := func() bool {
		_, err := readULEB32(body, &off)
		return err == nil
	}
	locals, err := readULEB32(body, &off)
	if err != nil {
		return false
	}
	for range locals {
		if !u32() || off >= len(body) || !simpleWasmValueType(body[off]) {
			return false
		}
		off++
	}
	depth := 1
	for off < len(body) {
		op := body[off]
		off++
		switch {
		case op == 0x01, op == 0x05, op == 0x0f, op == 0x1a, op == 0x1b: // nop, else, return, drop, select
		case op >= 0x45 && op <= 0xc4: // numeric instructions
		case op >= 0x02 && op <= 0x04: // block, loop, if
			if off == len(body) || body[off] != 0x40 && !simpleWasmValueType(body[off]) {
				return false
			}
			off++
			depth++
		case op == 0x0b: // end
			depth--
			if depth == 0 {
				return off == len(body)
			}
		case op == 0x0c, op == 0x0d, op >= 0x20 && op <= 0x23: // branches, locals, global.get
			if !u32() {
				return false
			}
		case op >= 0x28 && op <= 0x3e: // single-memory loads and stores
			align, err := readULEB32(body, &off)
			if err != nil || align > 3 || !u32() {
				return false
			}
		case op == 0x41, op == 0x42: // signed LEB integer constants
			for i := 0; ; i++ {
				if off == len(body) || i >= 10 || op == 0x41 && i >= 5 {
					return false
				}
				off++
				if body[off-1]&0x80 == 0 {
					break
				}
			}
		case op == 0x43: // f32.const
			off += 4
		case op == 0x44: // f64.const
			off += 8
		case op == 0xfc: // trunc_sat conversions only
			sub, err := readULEB32(body, &off)
			if err != nil || sub > 7 {
				return false
			}
		default:
			return false
		}
	}
	return false
}
