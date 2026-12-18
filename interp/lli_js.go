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
	case 5:
		return s.hold(reflect.ValueOf(lliClosure{name: lliCString(name), captures: [4]uint64{a, b, c, d}}))
	case 6:
		return s.invoke(lliCString(name), a, [4]uint64{b, c, d, e})
	}
	s.err = errors.New("interp: unsupported LLI call")
	return 0
}

// LLIModule owns an interpreted module and its Go handles. Stop subscriptions
// before Close. One live module is supported in each browser worker.
type LLIModule struct {
	s    *lliSession
	Code int
}

var errLLIBusy = errors.New("interp: LLI is busy")

// Close releases the interpreter. It may be retried after a suspended
// callback finishes. Any later delivery to an old callback returns zero.
func (m *LLIModule) Close() error {
	if !m.s.close() {
		return errLLIBusy
	}
	return nil
}

// Err reports an error raised during a callback.
func (m *LLIModule) Err() error {
	if m.s.running.Load() > 0 {
		return errLLIBusy
	}
	return m.s.err
}

// StartLLI runs main and keeps the interpreter available to event callbacks.
// Call Close when the host no longer needs the module.
func (c *Context) StartLLI(ir []byte) (*LLIModule, error) {
	if c.Target != TargetLLI {
		return nil, errors.New("interp: StartLLI requires TargetLLI")
	}
	if err := c.checkMode(); err != nil {
		return nil, err
	}
	if len(ir) == 0 {
		return nil, errors.New("interp: empty LLVM IR")
	}
	ctx := c.runContext()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := new(lliSession)
	s.running.Store(1)
	if !currentLLI.CompareAndSwap(nil, s) {
		return nil, errLLIBusy
	}
	s.dispose = func() { llivm.Unload(); currentLLI.CompareAndSwap(s, nil) }
	m := &LLIModule{s: s}
	ready := false
	defer func() {
		if !ready {
			s.drain.Store(true)
		}
		s.leave()
	}()
	s.callback = func(name string, words *[6]uint64) (uint64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		data := append([]byte(name), 0)
		result := llivm.Callback(&data[0], &words[0])
		runtime.KeepAlive(data)
		if e := llivm.Error(); e != nil {
			return 0, errors.New("interp: " + lliCString(e))
		}
		return result, nil
	}
	ok := llivm.Load(unsafe.Pointer(&ir[0]), uint32(len(ir)))
	runtime.KeepAlive(ir)
	if ok == 0 {
		return nil, errors.New("interp: " + lliCString(llivm.Error()))
	}
	m.Code = int(llivm.Run())
	if s.err != nil {
		return nil, s.err
	}
	ready = true
	return m, nil
}

func (c *Context) runLLI(ir []byte) (int, error) {
	m, err := c.StartLLI(ir)
	if err != nil {
		if c.runContext().Err() != nil {
			return -1, err
		}
		return 2, err
	}
	m.s.drain.Store(true)
	return m.Code, m.Close()
}
