//go:build llgo && js && wasm && llgo.dylink && !llgo.lli

package interp

import "syscall/js"

func (m *Module) startScript(*Context, js.Value) error { return ErrUnsupported }
