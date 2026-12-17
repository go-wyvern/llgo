//go:build js && wasm && llgo.interp

package hostwire

import (
	"errors"
	"sync/atomic"
	"syscall/js"
)

type Callback func(*Message, *Message)

func scriptCallback(args []any) js.Func {
	// Long-lived handlers should not pin unrelated argument buffers.
	callbacks := make([]Callback, len(args))
	for i, arg := range args {
		callbacks[i], _ = arg.(Callback)
	}
	return HandleJS(func(index int32, req *Message, _ js.Value) (*Message, error) {
		if index < 0 || int(index) >= len(callbacks) {
			return nil, errors.New("interp: invalid script callback index")
		}
		fn := callbacks[index]
		if fn == nil {
			return nil, errors.New("interp: invalid script callback")
		}
		reply := New(Return)
		fn(req, reply)
		if req.Len() != 0 {
			return nil, errors.New("interp: unexpected script callback arguments")
		}
		return reply, nil
	})
}

// Call is used only by generated guest functions.
func Call(path, name, signature string, args []any, results ...any) {
	call(path, name, signature, args, false, results...)
}

// Subscribe retains one JS function for all handlers of a registration.
// Explicit cancellation drops it early. At guest exit the whole guest
// instance, including its syscall/js function registry, is discarded.
func Subscribe(path, name, signature string, args []any) func() {
	return call(path, name, signature, args, true)
}

func call(path, name, signature string, args []any, retain bool, results ...any) (cancel func()) {
	host := js.Global().Get("__llgoInterpHost")
	if host.Type() != js.TypeFunction {
		panic("interp: missing browser host")
	}
	req := New(Invoke)
	req.Put(path)
	req.Put(name)
	req.Put(signature)
	callback := js.Null()
	var f js.Func
	for _, arg := range args {
		if cb, ok := arg.(Callback); ok {
			req.Put(cb != nil)
			if cb != nil && callback.IsNull() {
				f = scriptCallback(args)
				defer func() {
					if cancel == nil {
						f.Release()
					}
				}()
				callback = f.Value
			}
		} else {
			req.Put(arg)
		}
	}
	reply, err := InvokeJS(host, req, callback)
	if err != nil {
		panic(err)
	}
	if retain {
		var id uint64
		reply.Get(&id)
		// Mark it before calling the host. Cleanup may synchronously fire
		// another handler which tries to unsubscribe this one again.
		var stopped atomic.Bool
		cancel = func() {
			if stopped.Swap(true) {
				return
			}
			if !callback.IsNull() {
				defer f.Release()
			}
			msg := New(Unsubscribe)
			msg.Put(id)
			if _, err := InvokeJS(host, msg, js.Null()); err != nil {
				panic(err)
			}
		}
	}
	for _, dst := range results {
		reply.Get(dst)
	}
	if reply.Len() != 0 {
		panic("interp: invalid host response")
	}
	return cancel
}
