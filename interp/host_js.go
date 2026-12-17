//go:build js && wasm

package interp

import (
	"errors"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp/internal/hostwire"
)

// browserHost serves a single guest instance. The caller owns the JS function.
func (h hostPackages) browserHost(run *browserRun) js.Func {
	return hostwire.HandleJS(func(tag int32, req *hostwire.Message, cb js.Value) (*hostwire.Message, error) {
		if tag == hostwire.Failure {
			run.fail(errors.New(string(req.Bytes())))
			return hostwire.New(hostwire.Return), nil
		}
		if tag == hostwire.Unsubscribe {
			var id uint64
			req.Get(&id)
			if req.Len() != 0 || !cb.IsNull() {
				return nil, errors.New("interp: invalid unsubscribe request")
			}
			return hostwire.New(hostwire.Return), run.unsubscribe(id)
		}
		if tag != hostwire.Invoke {
			return nil, errors.New("interp: invalid host request")
		}
		if cb.IsNull() {
			return h.invoke(req, nil, run)
		}
		if cb.Type() != js.TypeFunction {
			return nil, errors.New("interp: invalid script callback")
		}
		return h.invoke(req, func(call *hostwire.Message) (*hostwire.Message, error) {
			return hostwire.InvokeJS(cb, call, js.Null())
		}, run)
	})
}
