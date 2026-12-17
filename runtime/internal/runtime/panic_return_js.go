//go:build llgo && llgo.dylink && js && wasm && llgo.wasm.gc.linear && !llgo.wasm.workers && !nogc && !baremetal

package runtime

import "unsafe"

// ArmPanicReturn offers a single call edge a normal-return path to a
// setjmp-backed defer dispatcher. Only that callee may accept, before it
// calls user code. An uninstrumented callee still uses SjLj.
func ArmPanicReturn(frame *Defer, code unsafe.Pointer) {
	gp := currentG
	if frame != nil && gp != nil && gp.defer_ == frame && gp.panic_ == nil && !gp.goexit {
		gp.panicSlot.owner, gp.panicSlot.next = frame, code
	}
}

func TakePanicReturn(code unsafe.Pointer) *Defer {
	gp := currentG
	if gp == nil || gp.panicSlot.next == nil {
		return nil
	}
	owner, next := gp.panicSlot.owner, gp.panicSlot.next
	gp.panicSlot.next, gp.panicSlot.owner = nil, nil
	if next == code && gp.defer_ == owner {
		return owner
	}
	return nil
}

// PanicOrReturn can return only through a chain of void tail calls, each
// of which has no remaining user code or defers. Nested unwinds and
// Goexit use the normal panic machinery.
func PanicOrReturn(v any, frame *Defer) {
	gp := currentG
	if frame == nil || gp == nil || gp.defer_ != frame || gp.panic_ != nil || gp.goexit ||
		v == nil || PanicPCSnapshot != nil {
		Panic(v)
		return
	}
	capturePanicCallerFrames(v)
	gp.pushPanic(v)
	gp.panicSlot.returned = frame
}

func FinishPanicReturn(frame *Defer) bool {
	gp := getg()
	returned := gp.panicSlot.returned
	gp.panicSlot.next, gp.panicSlot.owner, gp.panicSlot.returned = nil, nil, nil
	return returned == frame && gp.defer_ == frame && gp.panic_ != nil &&
		(*panicNode)(gp.panic_).defer_ == frame
}
