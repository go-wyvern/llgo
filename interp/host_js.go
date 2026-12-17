//go:build js && wasm

package interp

import (
	"errors"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp/internal/hostwire"
)

// browserHost serves a single guest instance. The caller owns the JS function.
func (h hostPackages) browserHost() js.Func {
	return hostwire.HandleJS(func(tag int32, req *hostwire.Message, cb js.Value) (*hostwire.Message, error) {
		if tag != hostwire.Invoke {
			return nil, errors.New("interp: invalid host request")
		}
		if cb.IsNull() {
			return h.invoke(req, nil)
		}
		if cb.Type() != js.TypeFunction {
			return nil, errors.New("interp: invalid script callback")
		}
		return h.invoke(req, func(call *hostwire.Message) (*hostwire.Message, error) {
			return hostwire.InvokeJS(cb, call, js.Null())
		})
	})
}
