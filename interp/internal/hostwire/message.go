// Package hostwire implements the value protocol shared by the Go host and
// generated LLGo imports. No addresses or Go runtime objects cross the pipe.
package hostwire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

const maxSize = 16 << 20

// Message frames a call or reply. The signature fixes the order and widths
// of the values. Lengths use int32 so nil and empty slices remain distinct.
type Message struct{ bytes.Buffer }

func Read(r io.Reader) (*Message, error) {
	var size uint32
	if err := binary.Read(r, binary.LittleEndian, &size); err != nil {
		return nil, err
	}
	if size > maxSize {
		return nil, errors.New("host call exceeds 16 MiB")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}
	return &Message{*bytes.NewBuffer(data)}, nil
}

func (m *Message) Send(w io.Writer) error {
	if m.Len() > maxSize {
		return errors.New("host call exceeds 16 MiB")
	}
	if err := binary.Write(w, binary.LittleEndian, uint32(m.Len())); err != nil {
		return err
	}
	_, err := w.Write(m.Bytes())
	return err
}

func (m *Message) Put(v any) {
	switch x := v.(type) {
	case int:
		v = int64(x)
	case uint:
		v = uint64(x)
	case string:
		m.Put([]byte(x))
		return
	case []byte:
		if x == nil {
			m.Put(int32(-1))
			return
		}
		if len(x) > maxSize {
			panic("host value exceeds 16 MiB")
		}
		m.Put(int32(len(x)))
		m.Write(x)
		return
	case *error:
		m.Put(*x != nil)
		if *x != nil {
			m.Put((*x).Error())
		}
		return
	}
	if err := binary.Write(&m.Buffer, binary.LittleEndian, v); err != nil {
		panic(err)
	}
}

// Get decodes into a pointer to a supported value. The host catches malformed
// requests at its dispatch boundary before invoking any user function.
func (m *Message) Get(dst any) {
	switch p := dst.(type) {
	case *int:
		var n int64
		m.Get(&n)
		*p = int(n)
	case *uint:
		var n uint64
		m.Get(&n)
		*p = uint(n)
	case *string:
		var b []byte
		m.Get(&b)
		*p = string(b)
	case *[]byte:
		var n int32
		m.Get(&n)
		if n == -1 {
			*p = nil
			return
		}
		if n < 0 || int(n) > m.Len() {
			panic("invalid host value length")
		}
		*p = m.Next(int(n))[:n:n]
	case *error:
		var failed bool
		m.Get(&failed)
		if failed {
			var msg string
			m.Get(&msg)
			*p = errors.New(msg)
		} else {
			*p = nil
		}
	default:
		if err := binary.Read(&m.Buffer, binary.LittleEndian, dst); err != nil {
			panic(err)
		}
	}
}

// Host calls and callback results travel from guest to host. A nonnegative
// tag in the opposite direction identifies the callback argument to invoke.
const (
	Invoke      int32 = -1
	Return      int32 = -2
	Failure     int32 = -3
	Unsubscribe int32 = -4 // js/wasm only
)

func New(tag int32) *Message {
	m := new(Message)
	m.Put(tag)
	return m
}

func Receive(r io.Reader) (int32, *Message, error) {
	m, err := Read(r)
	if err != nil {
		return 0, nil, err
	}
	var tag int32
	if err := binary.Read(&m.Buffer, binary.LittleEndian, &tag); err != nil {
		return 0, nil, io.ErrUnexpectedEOF
	}
	if tag == Failure {
		return 0, nil, errors.New(string(m.Bytes()))
	}
	return tag, m, nil
}

func Failed(reason string) *Message {
	if len(reason) > maxSize-8 {
		reason = "host call failed: diagnostic exceeds 16 MiB"
	}
	m := New(Failure)
	m.WriteString(reason)
	return m
}
