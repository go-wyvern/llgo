package jsimage

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

// Only A and B are rebuilt. Their slots change order and the imported
// functions use different type indices in the two images. The full image
// includes an unchanged function C and enough host imports to change the
// LEB length of every call operand in A.
func functionFixture(patch, edited bool) []byte {
	module := []byte("\x00asm\x01\x00\x00\x00")
	field := func(dst, data []byte) []byte {
		return append(binary.AppendUvarint(dst, uint64(len(data))), data...)
	}
	section := func(id byte, data []byte) {
		module = field(append(module, id), data)
	}
	name := func(s string) string { return string(field(nil, []byte(s))) }
	function := func(s string, t byte) string { return name("env") + name(s) + string([]byte{0, t}) }
	global := func(s string) string { return name("GOT.mem") + name(s) + "\x03\x7f\x01" }
	const (
		fn   = "\x60\x00\x01\x7f"
		noop = "\x60\x00\x00"
	)
	f := 128
	if patch {
		f = 0
		section(1, []byte("\x02"+noop+fn))
		section(2, []byte("\x03"+function("ext", 1)+function("main.C", 1)+global("G")))
		section(3, []byte{2, 1, 1})
		section(7, []byte("\x02"+name("B")+"\x00\x02"+name("A")+"\x00\x03"))
	} else {
		section(1, []byte("\x02"+fn+noop))
		imports := binary.AppendUvarint(nil, 131)
		for i := range f {
			imports = append(imports, function(fmt.Sprint(i), 1)...)
		}
		imports = append(imports, function("ext", 0)+global("H")+global("G")...)
		section(2, imports)
		section(3, []byte{3, 0, 0, 0})
		section(7, []byte("\x03"+name("A")+"\x00\x81\x01"+name("main.C")+"\x00\x82\x01"+name("B")+"\x00\x83\x01"))
	}
	a, b, c := []byte{0, 0x41, 0, 0xb}, []byte{0, 0x41, 2, 0xb}, []byte{0, 0x41, 3, 0xb}
	if edited {
		b[2] = 7
		// i32.const 16 looks like a call. The f64 immediate includes
		// bytes for global.get and end, none of which are instructions.
		a = []byte{0, 0x41, 0x10, 0x44, 0x23, 1, 0xb, 0x10, 2, 0x41, 0xff, 0x7f, 0x1a}
		bIndex, cIndex := f+3, f+2
		if patch {
			bIndex, cIndex = 2, 1
		}
		for _, idx := range []int{f, bIndex, cIndex} {
			a = binary.AppendUvarint(append(a, 0x10), uint64(idx))
			a = append(a, 0x6a)
		}
		g := byte(1)
		if patch {
			g = 0
		}
		a = append(a, 0x23, g, 0x6a, 0xb)
	}
	if patch {
		section(10, field(field([]byte{2}, b), a))
	} else {
		section(10, field(field(field([]byte{3}, a), c), b))
	}
	section(0, []byte(name("test")+"metadata"))
	return module
}

func TestReplaceFunctions(t *testing.T) {
	base, patch := functionFixture(false, false), functionFixture(true, true)
	before, delta := bytes.Clone(base), bytes.Clone(patch)
	got, err := ReplaceFunctions(base, patch, []string{"A", "B"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, functionFixture(false, true)) {
		t.Fatal("merged image differs from a full build")
	}
	got[0] = 1
	if !bytes.Equal(before, base) || !bytes.Equal(delta, patch) {
		t.Fatal("mutated an input image")
	}
}

func TestReplaceFunctionsRejectsIncompatible(t *testing.T) {
	base, patch := functionFixture(false, false), functionFixture(true, true)
	for _, names := range [][]string{nil, {"A"}, {"B", "B"}, {"A", "missing"}} {
		if _, err := ReplaceFunctions(base, patch, names); err == nil {
			t.Errorf("accepted names: %v", names)
		}
	}
	for _, tc := range [][2]string{
		{"ext", "foo"},                                   // unresolved import
		{"\x03ext\x00\x01", "\x03ext\x00\x00"},           // incompatible call
		{"\x03\x03\x02\x01\x01", "\x03\x03\x02\x00\x01"}, // changed B signature
		{"\x03\x7f\x01", "\x03\x7f\x00"},                 // global mutability
		{"\x23\x00\x6a", "\x23\x01\x6a"},                 // private global
		{"\x23\x00\x6a", "\xd2\x00\x6a"},                 // ref.func
		{"\x23\x00\x6a", "\xfc\x08\x6a"},                 // memory.init
		{"\x23\x00\x6a", "\x10\x04\x6a"},                 // missing local call
	} {
		bad := bytes.Replace(patch, []byte(tc[0]), []byte(tc[1]), 1)
		if bytes.Equal(bad, patch) {
			t.Fatalf("invalid fixture %q", tc[0])
		}
		if out, err := ReplaceFunctions(base, bad, []string{"A", "B"}); err == nil || out != nil {
			t.Errorf("accepted %q -> %q", tc[0], tc[1])
		}
	}
	for _, name := range []string{"__memory_base", "__table_base"} {
		m := &functionImage{globals: []symbol{{"env", name}}, globalTypes: []uint16{0x7f00}}
		l := functionLinks{m, m, make(map[int]int), make(map[int]int)}
		if _, err := l.resolve(0x23, 0); err == nil {
			t.Errorf("accepted private address %s", name)
		}
	}
	for i := range patch {
		if out, err := ReplaceFunctions(base, patch[:i], []string{"A", "B"}); err == nil && !bytes.Equal(out, functionFixture(false, true)) {
			t.Fatalf("accepted truncated patch at %d", i)
		}
	}
}

func TestReplaceFunctionBoundaries(t *testing.T) {
	base := functionFixture(false, false)
	patch := functionFixture(true, false)
	rename := func(data []byte, name string) []byte {
		return bytes.Replace(data, []byte("main.C"), []byte(name), 1)
	}
	if _, err := ReplaceFunctions(rename(base, "A$1$22"), patch, []string{"A"}); err == nil {
		t.Fatal("dropped a nested closure")
	}
	if _, err := ReplaceFunctions(rename(base, "B$1$22"), patch, []string{"A"}); err != nil {
		t.Fatal("rejected an unrelated closure", err)
	}
	if _, err := ReplaceFunctions(rename(base, "helper"), rename(functionFixture(true, true), "helper"), []string{"A", "B"}); err == nil {
		t.Fatal("resolved a host import to a non-main export")
	}
	funcs := []byte{3, 3, 2, 1, 1}
	private := bytes.Replace(patch, funcs, append(funcs, 5, 3, 1, 0, 1), 1)
	if _, err := ReplaceFunctions(base, private, []string{"A"}); err == nil {
		t.Fatal("accepted module with private memory")
	}
}
