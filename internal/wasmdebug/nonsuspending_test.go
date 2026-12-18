package wasmdebug

import (
	"slices"
	"testing"
)

func TestNonSuspendingExports(t *testing.T) {
	module := appendSection(slices.Clone(wasmHeader), 1, []byte{1, 0x60, 0, 0})
	module = appendSection(module, 2, []byte{1, 3, 'e', 'n', 'v', 1, 'f', 0, 0})
	module = appendSection(module, 3, []byte{3, 0, 0, 0})
	names := []struct {
		name  string
		index byte
	}{
		{"external", 0}, {"z", 1}, {"calls", 2}, {"first", 3},
		{"asyncify_start_unwind", 3}, {"last", 3}, {"a", 1},
	}
	exports := []byte{byte(len(names))}
	for _, e := range names {
		exports = append(exports, byte(len(e.name)))
		exports = append(exports, e.name...)
		exports = append(exports, 0, e.index)
	}
	module = appendSection(module, 7, exports)
	code := []byte{
		3,
		5, 0, 0x41, 0x10, 0x1a, 0x0b, // i32.const 16; drop
		4, 0, 0x10, 0, 0x0b, // call import
		2, 0, 0x0b, // Asyncify entry, with two aliases
	}
	got, err := NonSuspendingExports(appendSection(slices.Clone(module), 10, code))
	if err != nil || !slices.Equal(got, []string{"a", "z"}) {
		t.Fatalf("got %q, %v", got, err)
	}
	// An unfamiliar import shape must never shift body indices.
	mixed := appendSection(slices.Clone(wasmHeader), 2, []byte{1, 0, 0, 2, 0, 1})
	mixed = appendSection(mixed, 3, []byte{1, 0})
	mixed = appendSection(mixed, 7, []byte{1, 1, 'f', 0, 0})
	mixed = appendSection(mixed, 10, []byte{1, 2, 0, 0x0b})
	if got, err := NonSuspendingExports(mixed); err != nil || len(got) != 0 {
		t.Fatalf("unexpected evidence for unsupported host: %q, %v", got, err)
	}
	for n := 0; n < len(code); n++ {
		if got, err := NonSuspendingExports(appendSection(slices.Clone(module), 10, code[:n])); err == nil || len(got) != 0 {
			t.Fatalf("truncated code at %d returned %q, %v", n, got, err)
		}
	}
}

func TestNonSuspendingLeaf(t *testing.T) {
	// The load in a panic-return helper uses offset 16. It is safe only
	// when 0x10 is decoded as an immediate and never as an opcode.
	load := []byte{0x23, 2, 0x28, 2, 0x10, 0x1a}
	if !nonSuspendingLeaf(append(append([]byte{0}, load...), 0x0b)) {
		t.Fatal("load at offset 16 incorrectly classified as a call")
	}
	for _, unsafe := range [][]byte{
		{0x10, 0}, {0x11, 0, 0}, {0x12, 0}, {0x13, 0, 0}, {0x14, 0}, {0x15, 0},
		{0x08, 0}, {0x09, 0}, {0x0a}, // throw, rethrow, throw_ref
		{0xd2, 0}, {0x24, 0}, {0xe2, 0}, {0xfc, 8}, {0xff},
		{0x28, 0x40, 0, 0},               // multi-memory
		{0x0b, 0x10, 0}, {0x44, 0x10, 0}, // early end, truncated double
	} {
		body := append(append([]byte{0}, load...), unsafe...)
		if nonSuspendingLeaf(append(body, 0x0b)) {
			t.Errorf("accepted %x", unsafe)
		}
	}
}
