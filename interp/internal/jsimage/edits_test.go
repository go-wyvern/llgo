package jsimage

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func TestEditData(t *testing.T) {
	// Side module with __memory_base in imported global #1 and two
	// independent slots in a single relocatable data segment.
	image := []byte("\x00asm\x01\x00\x00\x00\x00\x10\x08dylink.0\x01\x05\x80\x02\x04\x08\x02")
	section := func(id byte, body string) {
		image = append(image, id, byte(len(body)))
		image = append(image, body...)
	}
	section(2, "\x02\x03env\x01g\x03\x7f\x00\x03env\x0d__memory_base\x03\x7f\x00")
	section(6, "\x02\x7f\x00\x41\x18\x0b\x7f\x00\x41\x00\x0b")
	section(7, "\x02\x01i\x03\x02\x01f\x03\x03")
	payload := make([]byte, 40)
	binary.LittleEndian.PutUint64(payload[8:], math.Float64bits(1))
	binary.LittleEndian.PutUint64(payload[32:], 1)
	section(11, "\x01\x00\x23\x01\x0b\x28"+string(payload))
	start := len(image) - len(payload)
	names := [2]string{"i", "f"}
	values := [2][]uint64{{123}, {math.Float64bits(3.5)}}
	for i := range image {
		if EditData(image[:i], names, values) {
			t.Fatalf("accepted truncated module: %d", i)
		}
	}
	before := bytes.Clone(image)
	if EditData(image, [2]string{"i", "g"}, values) || !bytes.Equal(before, image) {
		t.Fatal("partial write on missing export")
	}
	if EditData(image, names, [2][]uint64{{1, 2}, {3}}) || !bytes.Equal(before, image) {
		t.Fatal("wrong slot size")
	}
	// An integer table of four values at zero overlaps the float
	// table, despite both of their size words being correct.
	overlapping := bytes.Clone(image)
	overlapping[bytes.Index(image, []byte{0x41, 0x18})+1] = 0
	binary.LittleEndian.PutUint64(overlapping[start+32:], 4)
	if EditData(overlapping, names, [2][]uint64{{1, 2, 3, 4}, {0}}) {
		t.Fatal("accepted overlapping tables")
	}
	if !EditData(image, names, values) {
		t.Fatal("did not update")
	}
	binary.LittleEndian.PutUint64(before[start:], values[1][0])
	binary.LittleEndian.PutUint64(before[start+24:], values[0][0])
	if !bytes.Equal(before, image) {
		t.Fatal("modified bytes outside the supplied data")
	}
}
