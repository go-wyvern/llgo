//go:build js && wasm && llgo.interp

package hostwire

import (
	"errors"
	"syscall/js"
)

type Callback func(*Message, *Message)

func scriptCallback(args []any) js.Func {
	return HandleJS(func(index int32, req *Message, _ js.Value) (*Message, error) {
		if index < 0 || int(index) >= len(args) {
			return nil, errors.New("interp: invalid script callback index")
		}
		fn, ok := args[index].(Callback)
		if !ok || fn == nil {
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
	host := js.Global().Get("__llgoInterpHost")
	if host.Type() != js.TypeFunction {
		panic("interp: missing browser host")
	}
	req := New(Invoke)
	req.Put(path)
	req.Put(name)
	req.Put(signature)
	callback := js.Null()
	for _, arg := range args {
		if cb, ok := arg.(Callback); ok {
			req.Put(cb != nil)
			if cb != nil && callback.IsNull() {
				f := scriptCallback(args)
				defer f.Release()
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
	for _, dst := range results {
		reply.Get(dst)
	}
	if reply.Len() != 0 {
		panic("interp: invalid host response")
	}
}
