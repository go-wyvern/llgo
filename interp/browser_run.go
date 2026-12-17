//go:build (darwin && arm64 && cgo && !ios && !llgo) || (js && wasm)

package interp

import (
	"fmt"
	"reflect"

	"github.com/xgo-dev/llgo/interp/internal/hostwire"
)

// One js/wasm instance owns its objects and subscriptions. The native
// transport passes a nil run and only exchanges values.
type browserRun struct {
	codecs  map[string]*hostwire.Codec
	ids     map[any]uint64
	objects []any
	next    uint64
	events  map[uint64]registration
	closed  bool
	failed  chan struct{}
	err     error
}

type registration struct {
	scope  *callbackScope
	cancel func()
}

func newBrowserRun() *browserRun {
	return &browserRun{
		ids:    make(map[any]uint64),
		codecs: make(map[string]*hostwire.Codec),
		events: make(map[uint64]registration),
		failed: make(chan struct{}),
	}
}

func (r *browserRun) codec(pkg registeredPackage) *hostwire.Codec {
	if !pkg.typed {
		return nil
	}
	c := r.codecs[pkg.Path]
	if c == nil {
		c = &hostwire.Codec{Types: pkg.wireTypes, Handle: r.handle, Object: r.object}
		r.codecs[pkg.Path] = c
	}
	return c
}

// Pointers stay in the host. Repeated references to one object get one ID,
// including when the object travels back through a callback.
func (r *browserRun) handle(p any) uint64 {
	id := r.ids[p]
	if id == 0 {
		r.objects = append(r.objects, p)
		id = uint64(len(r.objects))
		r.ids[p] = id
	}
	return id
}

func (r *browserRun) object(t reflect.Type, id uint64) any {
	if id == 0 || id > uint64(len(r.objects)) || reflect.TypeOf(r.objects[id-1]) != t {
		panic(fmt.Sprintf("interp: invalid host object %d for %s", id, t))
	}
	return r.objects[id-1]
}

func (r *browserRun) put(m *hostwire.Message, v reflect.Value, codec *hostwire.Codec) {
	switch {
	case v.Type() == reflect.TypeFor[error]():
		e, _ := v.Interface().(error)
		m.Put(&e)
	case v.Kind() == reflect.Pointer:
		var id uint64
		if !v.IsNil() {
			id = r.handle(v.Interface())
		}
		m.Put(id)
	case codec != nil && needsCodec(v.Type()):
		codec.Put(m, v)
	default:
		m.Put(v.Interface())
	}
}

func (r *browserRun) get(m *hostwire.Message, t reflect.Type, codec *hostwire.Codec) reflect.Value {
	if codec != nil && needsCodec(t) {
		return codec.Get(m, t)
	}
	if t.Kind() != reflect.Pointer {
		v := reflect.New(t)
		m.Get(v.Interface())
		return v.Elem()
	}
	var id uint64
	m.Get(&id)
	if id == 0 {
		return reflect.Zero(t)
	}
	return reflect.ValueOf(r.object(t, id))
}

func (r *browserRun) subscribe(scope *callbackScope, cancel func()) uint64 {
	r.next++
	id := r.next
	r.events[id] = registration{scope, cancel}
	// Cancellation can run while a host registration yields.
	if r.closed || r.err != nil {
		_ = r.unsubscribe(id)
	}
	return id
}

// Revoke the bridge before calling user cleanup, even if it fires an event
// or panics. A stale handler must not keep the Wasm instance alive.
func (r *browserRun) unsubscribe(id uint64) (err error) {
	e, ok := r.events[id]
	if !ok {
		return fmt.Errorf("interp: unknown event subscription %d", id)
	}
	delete(r.events, id)
	if e.scope != nil {
		e.scope.close()
	}
	if e.cancel != nil {
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("interp: unsubscribe: %v", v)
			}
		}()
		e.cancel()
	}
	return nil
}

func (r *browserRun) close() error {
	r.closed = true
	for id := range r.events {
		if err := r.unsubscribe(id); err != nil && r.err == nil {
			r.err = err
		}
	}
	return r.err
}

func (r *browserRun) fail(err error) {
	if r.err == nil {
		r.err = err
		close(r.failed)
	}
}

// Event handlers run on the JS event loop. Do not hold a lock across
// the call: a handler can unsubscribe itself before it returns. Unlike a
// synchronous callback, a delayed failure has no caller in the guest. Wake
// RunIR and return zero values to the event source, just as for late events.
func (c *callbackScope) fire(index int, t reflect.Type, args []reflect.Value) (results []reflect.Value) {
	r := c.run
	if r != nil && !r.closed && r.err == nil {
		defer func() {
			if v := recover(); v != nil {
				// os.Exit can terminate the guest without producing a JS
				// result. Keep actual callback errors even if main also
				// returned (for example, after a deferred channel close).
				_, failed := v.(callbackFailure)
				if !r.closed || failed {
					r.fail(fmt.Errorf("interp: event callback: %v", v))
				}
				results = zeroResults(t)
			}
		}()
		return c.call(index, t, args)
	}
	return zeroResults(t)
}

func zeroResults(t reflect.Type) []reflect.Value {
	values := make([]reflect.Value, t.NumOut())
	for i := range values {
		values[i] = reflect.Zero(t.Out(i))
	}
	return values
}
