//go:build llgo && js && wasm && llgo.lli

package interp

import (
	"errors"
	"reflect"
	"runtime"
	"sync/atomic"
	"unsafe"

	"github.com/xgo-dev/llgo/interp/internal/llivm"
)

// LLVM's external function callbacks are process-wide, so only one instance
// may own them in this worker.
var currentLLI atomic.Pointer[lliSession]

func lliCString(p *byte) string {
	if p == nil {
		return ""
	}
	var n int
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}

//export llgo_lli_dispatch
func lliDispatch(argc uint32, name *byte, a, b, c, d, e uint64) uint64 {
	s := currentLLI.Load()
	if s == nil || s.err != nil {
		return 0
	}
	switch argc {
	case 2:
		return s.hold(reflect.ValueOf(string(unsafe.Slice(name, int(a)))))
	case 6:
		return s.invoke(lliCString(name), a, [4]uint64{b, c, d, e})
	}
	s.err = errors.New("interp: unsupported LLI call")
	return 0
}

func (c *Context) runLLI(ir []byte) (int, error) {
	if len(ir) == 0 {
		return 2, errors.New("interp: empty LLVM IR")
	}
	if err := c.runContext().Err(); err != nil {
		return -1, err
	}
	s := new(lliSession)
	if !currentLLI.CompareAndSwap(nil, s) {
		return 2, errors.New("interp: LLI is busy")
	}
	defer currentLLI.Store(nil)
	defer llivm.Unload()
	ok := llivm.Load(unsafe.Pointer(&ir[0]), uint32(len(ir)))
	runtime.KeepAlive(ir)
	if ok == 0 {
		return 2, errors.New("interp: " + lliCString(llivm.Error()))
	}
	code := llivm.Run()
	if s.err != nil {
		return 2, s.err
	}
	return int(code), nil
}
