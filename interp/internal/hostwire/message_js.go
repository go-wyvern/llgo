//go:build js && wasm

package hostwire

import (
	"bytes"
	"errors"
	"syscall/js"
)

// JavaScript carries the message (including its tag) in a Uint8Array. Copy
// across the two Wasm heaps so neither side borrows memory from the other.
func (m *Message) jsBytes() js.Value {
	if m.Len() > maxSize {
		panic("host call exceeds 16 MiB")
	}
	b := js.Global().Get("Uint8Array").New(m.Len())
	if js.CopyBytesToJS(b, m.Bytes()) != m.Len() {
		panic("interp: short JavaScript message write")
	}
	return b
}

func jsMessage(b js.Value) (int32, *Message) {
	if b.Type() != js.TypeObject || !b.InstanceOf(js.Global().Get("Uint8Array")) {
		panic("interp: expected a Uint8Array")
	}
	n := b.Length()
	if n < 4 || n > maxSize {
		panic("interp: invalid JavaScript message size")
	}
	data := make([]byte, n)
	if js.CopyBytesToGo(data, b) != n {
		panic("interp: short JavaScript message read")
	}
	m := &Message{*bytes.NewBuffer(data)}
	var tag int32
	m.Get(&tag)
	return tag, m
}

// HandleJS keeps panics inside the current Go runtime. A string denotes a
// transport failure. Ordinary Go error results travel in the response bytes.
func HandleJS(fn func(int32, *Message, js.Value) (*Message, error)) js.Func {
	return js.FuncOf(func(_ js.Value, args []js.Value) (result any) {
		defer func() {
			if v := recover(); v != nil {
				result = "interp: panic in JavaScript callback"
				switch reason := v.(type) {
				case string:
					result = "interp: panic in JavaScript callback: " + reason
				case error:
					result = "interp: panic in JavaScript callback: " + reason.Error()
				}
			}
		}()
		if len(args) != 2 {
			return "interp: expected a message and callback"
		}
		tag, req := jsMessage(args[0])
		reply, err := fn(tag, req, args[1])
		if err != nil {
			return err.Error()
		}
		return reply.jsBytes()
	})
}

// InvokeJS runs synchronously. The caller owns the optional callback and
// determines its lifetime.
func InvokeJS(fn js.Value, req *Message, callback js.Value) (*Message, error) {
	result := fn.Invoke(req.jsBytes(), callback)
	if result.Type() == js.TypeString {
		return nil, errors.New(result.String())
	}
	tag, reply := jsMessage(result)
	if tag != Return {
		return nil, errors.New("interp: unexpected JavaScript response")
	}
	return reply, nil
}
