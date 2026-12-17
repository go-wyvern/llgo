//go:build js && wasm && llgo.interp

package hostwire

import (
	"errors"
	"fmt"
	"sync/atomic"
	"syscall/js"
	_ "unsafe"
)

type Callback func(*Message, *Message)

// Only the goroutine handling the synchronous JS call must not park.
// An Async handler launched from it runs on its own logical goroutine.
//
//go:linkname inCallback github.com/xgo-dev/llgo/runtime/internal/runtime.InWasmEvent
func inCallback() bool

func CheckWait() {
	if inCallback() {
		panic("interp: cannot wait in a synchronous callback, use Async for a void event handler")
	}
}

// A panic after the event yielded has no synchronous JS caller left.
func RecoverEvent() {
	if v := recover(); v != nil {
		msg := Failed(fmt.Sprintf("interp: async event: %v", v))
		_, _ = InvokeJS(js.Global().Get("__llgoInterpHost"), msg, js.Null())
	}
}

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
		} else if v, ok := arg.(Value); ok {
			v.WriteToMessage(req)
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
		if v, ok := dst.(Value); ok {
			v.ReadFromMessage(reply)
		} else {
			reply.Get(dst)
		}
	}
	if reply.Len() != 0 {
		panic("interp: invalid host response")
	}
	return cancel
}
