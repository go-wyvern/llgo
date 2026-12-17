package ssa

// DynamicWasmRuntime requires the single-worker dynamic runtime. Its
// methods are absent in older runtimes and in unrelated Wasm profiles.
func (p Program) DynamicWasmRuntime() bool {
	return p.target != nil && p.target.GOOS == "js" && p.target.GOARCH == "wasm" &&
		p.LogicalGoroutineLocalityEnabled() && !p.ThreadLocalGCRootsEnabled() &&
		p.hasRuntimeHelper("TakePanicReturn")
}

// TakePanicReturn saves permission in this invocation, not in a global
// that would be inherited by arbitrary callees or recursive activations.
func (b Builder) TakePanicReturn() {
	b.Func.panicReturn = b.Call(b.Pkg.rtFunc("TakePanicReturn"), b.PtrCast(b.Prog.VoidPtr(), b.Func.Expr))
}

// ForwardPanicReturn passes permission through a proven void tail edge.
func (b Builder) ForwardPanicReturn(fn Expr) {
	if owner := b.Func.panicReturn; !owner.IsNil() {
		b.Call(b.Pkg.rtFunc("ArmPanicReturn"), owner, b.PtrCast(b.Prog.VoidPtr(), fn))
	}
}

// CallWithPanicReturn checks for a returned panic before resuming user
// code. The normal epilogues already unlinked the callee GC roots, so
// enter the existing panic block directly, without setjmp replay.
func (b Builder) CallWithPanicReturn(fn Expr) Expr {
	d := b.Func.defer_
	if d == nil || d.noSetjmp || d.panicBlk == nil || fn.kind != vkClosure {
		return b.Call(fn)
	}
	code := b.PtrCast(b.Prog.VoidPtr(), b.Field(fn, 0))
	b.Call(b.Pkg.rtFunc("ArmPanicReturn"), d.data, code)
	ret := b.Call(fn)
	pending := b.Call(b.Pkg.rtFunc("FinishPanicReturn"), d.data)
	next := b.Func.MakeBlock()
	b.If(pending, d.panicBlk, next)
	b.ContinueAt(next)
	return ret
}

func (b Builder) HasPanicReturn() bool { return !b.Func.panicReturn.IsNil() }
