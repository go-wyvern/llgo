//go:build (darwin && arm64 && cgo && !ios && !llgo) || (js && wasm)

package interp

import (
	"fmt"
	"reflect"
	"sync"

	"github.com/xgo-dev/llgo/interp/internal/hostwire"
)

// Each transport invokes guest callbacks on the current call's connection.
type invokeCallback func(*hostwire.Message) (*hostwire.Message, error)

func (h hostPackages) invoke(req *hostwire.Message, callback invokeCallback) (reply *hostwire.Message, err error) {
	var path, name, sig string
	defer func() {
		if v := recover(); v != nil {
			reply = nil
			if transport, ok := v.(callbackFailure); ok {
				err = transport.error
				return
			}
			err = fmt.Errorf("interp: host call %s.%s: %v", path, name, v)
		}
	}()
	req.Get(&path)
	req.Get(&name)
	req.Get(&sig)
	f := reflect.ValueOf(h[path].Funcs[name])
	if !f.IsValid() {
		return nil, fmt.Errorf("interp: unregistered host function %s.%s", path, name)
	}
	t := f.Type()
	if sig != t.String() {
		return nil, fmt.Errorf("interp: incompatible host function %s.%s: image needs %s, got %s", path, name, sig, t)
	}
	var scope callbackScope
	args := make([]reflect.Value, t.NumIn())
	for i := range args {
		if t.In(i).Kind() == reflect.Func {
			var present bool
			req.Get(&present)
			if !present {
				args[i] = reflect.Zero(t.In(i))
				continue
			}
			if callback == nil {
				return nil, fmt.Errorf("interp: missing script callback for %s.%s", path, name)
			}
			if scope.callback == nil {
				scope.callback = callback
				defer scope.close()
			}
			args[i] = scope.bind(i, t.In(i))
			continue
		}
		arg := reflect.New(t.In(i))
		req.Get(arg.Interface())
		args[i] = arg.Elem()
	}
	if req.Len() != 0 {
		return nil, fmt.Errorf("interp: unexpected arguments for %s.%s", path, name)
	}
	reply = hostwire.New(hostwire.Return)
	for _, result := range f.Call(args) {
		if result.Type() == reflect.TypeFor[error]() {
			e, _ := result.Interface().(error)
			reply.Put(&e)
		} else {
			reply.Put(result.Interface())
		}
	}
	return reply, nil
}

// A callback signature has no extra slot for transport failures. Propagate
// them through invoke without conflating a host panic with a transport error.
type callbackFailure struct{ error }

// A callback belongs only to its host invocation. Closing the scope prevents
// retained closures from using a later invocation's connection.
type callbackScope struct {
	mu       sync.Mutex
	callback invokeCallback
}

func (c *callbackScope) close() {
	c.mu.Lock()
	c.callback = nil
	c.mu.Unlock()
}

func (c *callbackScope) bind(index int, t reflect.Type) reflect.Value {
	return reflect.MakeFunc(t, func(args []reflect.Value) []reflect.Value {
		if !c.mu.TryLock() {
			panic("interp: simultaneous script callbacks in one host call")
		}
		defer c.mu.Unlock()
		if c.callback == nil {
			panic("interp: expired script callback")
		}
		call := hostwire.New(int32(index))
		for _, arg := range args {
			call.Put(arg.Interface())
		}
		reply, err := c.callback(call)
		if err != nil {
			panic(callbackFailure{err})
		}
		results := make([]reflect.Value, t.NumOut())
		for i := range results {
			v := reflect.New(t.Out(i))
			reply.Get(v.Interface())
			results[i] = v.Elem()
		}
		if reply.Len() != 0 {
			panic("invalid script callback response")
		}
		return results
	})
}
