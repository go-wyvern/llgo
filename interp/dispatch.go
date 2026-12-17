//go:build (darwin && arm64 && cgo && !ios && !llgo) || (js && wasm)

package interp

import (
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"

	"github.com/xgo-dev/llgo/interp/internal/hostwire"
)

// Each transport invokes guest callbacks on the current call's connection.
type invokeCallback func(*hostwire.Message) (*hostwire.Message, error)

func (h hostPackages) invoke(req *hostwire.Message, callback invokeCallback, run *browserRun) (reply *hostwire.Message, err error) {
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
	pkg := h[path]
	binding := pkg.calls[name]
	f := binding.fn
	if !f.IsValid() {
		return nil, fmt.Errorf("interp: unregistered host function %s.%s", path, name)
	}
	t := f.Type()
	if got := binding.signature; sig != got {
		return nil, fmt.Errorf("interp: incompatible host function %s.%s: image needs %s, got %s", path, name, sig, got)
	}
	if run == nil && pkg.browserOnly {
		return nil, fmt.Errorf("%w: host objects and events require js/wasm", ErrUnsupported)
	}
	codec := run.codec(pkg)
	var scope *callbackScope
	// A failed registration must not leave live callbacks in the host.
	defer func() {
		if scope != nil {
			scope.close()
		}
	}()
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
			if scope == nil {
				scope = &callbackScope{run: run, callback: callback, codec: codec, once: binding.mode == awaitCall}
			}
			args[i] = scope.bind(i, t.In(i), binding.event)
			continue
		}
		args[i] = run.get(req, t.In(i), codec)
	}
	if req.Len() != 0 {
		return nil, fmt.Errorf("interp: unexpected arguments for %s.%s", path, name)
	}
	reply = hostwire.New(hostwire.Return)
	var results []reflect.Value
	if t.IsVariadic() {
		results = f.CallSlice(args)
	} else {
		results = f.Call(args)
	}
	if binding.event {
		cancel := results[0].Interface().(func())
		reply.Put(run.subscribe(scope, cancel))
		scope = nil // the run now owns it
		return reply, nil
	}
	for _, result := range results {
		run.put(reply, result, codec)
	}
	return reply, nil
}

// A callback signature has no extra slot for transport failures. Propagate
// them through invoke without conflating a host panic with a transport error.
type callbackFailure struct{ error }

type callbackScope struct {
	mu        sync.Mutex
	callback  invokeCallback
	run       *browserRun
	codec     *hostwire.Codec
	once      bool
	delivered atomic.Bool
}

func (c *callbackScope) close() {
	c.mu.Lock()
	c.callback = nil
	c.run = nil
	c.codec = nil
	c.mu.Unlock()
}

func (c *callbackScope) bind(index int, t reflect.Type, event bool) reflect.Value {
	return reflect.MakeFunc(t, func(args []reflect.Value) []reflect.Value {
		if event {
			// A host can complete inline, even more than once before
			// registration returns. Drop duplicates before encoding.
			if c.once && c.delivered.Swap(true) {
				return nil
			}
			return c.fire(index, t, args)
		}
		if !c.mu.TryLock() {
			panic("interp: simultaneous script callbacks in one host call")
		}
		defer c.mu.Unlock()
		if c.callback == nil {
			panic("interp: expired script callback")
		}
		return c.call(index, t, args)
	})
}

func (c *callbackScope) call(index int, t reflect.Type, args []reflect.Value) []reflect.Value {
	run, codec := c.run, c.codec
	call := hostwire.New(int32(index))
	for _, arg := range args {
		run.put(call, arg, codec)
	}
	reply, err := c.callback(call)
	if err != nil {
		panic(callbackFailure{err})
	}
	results := make([]reflect.Value, t.NumOut())
	for i := range results {
		results[i] = run.get(reply, t.Out(i), codec)
	}
	if reply.Len() != 0 {
		panic("invalid script callback response")
	}
	return results
}
