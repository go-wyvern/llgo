package hostwire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"reflect"
	"testing"
)

func TestMessageRoundTrip(t *testing.T) {
	values := []any{
		true, false, -1, int8(-2), int16(-3), int32(-4), int64(math.MinInt64),
		^uint(0), uint8(1), uint16(2), uint32(3), uint64(math.MaxUint64),
		float32(math.Inf(-1)), math.Inf(1), "", "a\x00\xff", []byte(nil), []byte{}, []byte{0, 255},
	}
	var m Message
	for _, v := range values {
		m.Put(v)
	}
	m.Put(math.Float32frombits(0x7fc00042))
	m.Put(math.Copysign(0, -1))
	var ok error
	failed := errors.New("bad\xff")
	m.Put(&failed)
	m.Put(&ok)

	var buf bytes.Buffer
	if err := m.Send(&buf); err != nil {
		t.Fatal(err)
	}
	got, err := Read(&buf)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range values {
		dst := reflect.New(reflect.TypeOf(want))
		got.Get(dst.Interface())
		if v := dst.Elem().Interface(); !reflect.DeepEqual(v, want) {
			t.Fatalf("got %#v, want %#v (%T)", v, want, want)
		}
	}
	var nan float32
	var zero float64
	got.Get(&nan)
	got.Get(&zero)
	if math.Float32bits(nan) != 0x7fc00042 || math.Float64bits(zero) != 1<<63 {
		t.Fatalf("lost float bits: %x, %x", math.Float32bits(nan), math.Float64bits(zero))
	}
	got.Get(&err)
	if err == nil || err.Error() != failed.Error() {
		t.Fatalf("got %v, want %v", err, failed)
	}
	got.Get(&err)
	if err != nil || got.Len() != 0 || buf.Len() != 0 {
		t.Fatalf("last error %v, trailing bytes %d/%d", err, got.Len(), buf.Len())
	}
}

func TestInvalidFrames(t *testing.T) {
	for _, data := range [][]byte{{1, 0}, {2, 0, 0, 0, 1}} {
		if _, err := Read(bytes.NewReader(data)); err != io.ErrUnexpectedEOF {
			t.Fatalf("Read(%x): got %v, want unexpected EOF", data, err)
		}
	}
	header := binary.LittleEndian.AppendUint32(nil, maxSize+1)
	if _, err := Read(bytes.NewReader(header)); err == nil || err == io.EOF {
		t.Fatalf("oversize frame not rejected at header: %v", err)
	}
	m := Message{*bytes.NewBuffer(make([]byte, maxSize+1))}
	if err := m.Send(io.Discard); err == nil {
		t.Fatal("sent oversized frame")
	}
	mustPanic(t, "host value exceeds 16 MiB", func() { m.Put(m.Bytes()) })
}

func TestInvalidValues(t *testing.T) {
	for _, n := range []int32{-2, 1, math.MaxInt32} {
		var m Message
		m.Put(n)
		mustPanic(t, "invalid host value length", func() { m.Get(new([]byte)) })
	}
	var empty Message
	mustPanic(t, io.EOF, func() { empty.Get(new(int)) })
}

func mustPanic(t *testing.T, want any, f func()) {
	t.Helper()
	defer func() {
		if got := recover(); got != want {
			t.Fatalf("panic = %v, want %v", got, want)
		}
	}()
	f()
}
