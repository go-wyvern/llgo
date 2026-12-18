//go:build llgo && js && wasm && llgo.dylink && llgo.lli

package interp

import (
	"fmt"
	"syscall/js"
	"unsafe"
)

//export llgo_invoke
func scriptInvoke(name *byte, recv, a, b, c, d uint64) uint64 {
	return lliDispatch(6, name, recv, a, b, c, d)
}

//export llgo_string
func scriptString(data *byte, n uint64) uint64 {
	return lliDispatch(2, data, n, 0, 0, 0, 0)
}

//export llgo_closure
func scriptClosure(name *byte, a, b, c, d uint64) uint64 {
	return lliDispatch(5, name, a, b, c, d, 0)
}

//go:noinline
func scriptMain(index uintptr) uint64 {
	fn := [2]uintptr{index, 0}
	return (*(*func() uint64)(unsafe.Pointer(&fn)))()
}

//go:noinline
func scriptCallback(index uintptr, args *[6]uint64) uint64 {
	type callback func(uint64, uint64, uint64, uint64, uint64, uint64) uint64
	fn := [2]uintptr{index, 0}
	return (*(*callback)(unsafe.Pointer(&fn)))(args[0], args[1], args[2], args[3], args[4], args[5])
}

func (m *Module) startScript(c *Context, callbacks js.Value) error {
	ctx := c.runContext()
	s, err := newLLISession(m.unload)
	if err != nil {
		return err
	}
	m.s = s
	defer s.leave()
	indices := make(map[string]uintptr)
	s.callback = func(name string, words *[6]uint64) (uint64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		index := indices[name]
		if index == 0 {
			v := callbacks.Get(name)
			if v.Type() != js.TypeNumber {
				return 0, fmt.Errorf("interp: missing Wasm callback %q", name)
			}
			index = uintptr(v.Int())
			indices[name] = index
		}
		return scriptCallback(index, words), nil
	}
	m.Code = int(scriptMain(uintptr(callbacks.Get("main.main").Int())))
	return s.err
}
