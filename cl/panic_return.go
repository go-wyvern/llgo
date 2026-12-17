package cl

import "golang.org/x/tools/go/ssa"

// Only plain void functions with no defer state or synthetic cleanup
// can return a panic to a guard through their ordinary return edge.
func (p *context) canReturnPanic(fn *ssa.Function) bool {
	if p.options.ShadowStack || p.options.DebuggerFrames || p.options.Trace ||
		fn.Synthetic != "" || fn.Recover != nil || fn.Signature.Results().Len() != 0 ||
		p.locality.function.entry != nil || !p.prog.DynamicWasmRuntime() ||
		excludeSafepointPackage(safepointPackagePath(fn)) {
		return false
	}
	found := false
	for _, block := range fn.Blocks {
		for _, instr := range block.Instrs {
			switch v := instr.(type) {
			case *ssa.Defer, *ssa.RunDefers:
				return false
			case *ssa.Panic:
				found = true
			case *ssa.Call:
				if _, ok := v.Call.Value.(*ssa.Function); ok && voidTailCall(block, &v.Call) {
					found = true
				}
			}
		}
	}
	return found
}

func voidTailCall(block *ssa.BasicBlock, call *ssa.CallCommon) bool {
	instr := block.Instrs
	n := len(instr)
	if n < 2 || call.Signature().Results().Len() != 0 {
		return false
	}
	v, ok := instr[n-2].(*ssa.Call)
	if !ok || &v.Call != call {
		return false
	}
	ret, ok := instr[n-1].(*ssa.Return)
	return ok && len(ret.Results) == 0
}

// Keep the registration and the protected callback in one basic block.
// This rules out conditional registration and calls following RunDefers.
func (p *context) guardPanicReturn(block *ssa.BasicBlock, call *ssa.CallCommon) bool {
	if p.options.ShadowStack || p.options.DebuggerFrames || p.options.Trace ||
		p.goFn.Recover == nil || len(call.Args) != 0 || call.Signature().Results().Len() != 0 ||
		!p.prog.DynamicWasmRuntime() {
		return false
	}
	if _, ok := call.Value.(*ssa.Parameter); !ok {
		return false
	}
	armed := false
	for _, instr := range block.Instrs {
		if v, ok := instr.(*ssa.Call); ok && &v.Call == call {
			return armed
		}
		switch v := instr.(type) {
		case *ssa.Defer:
			armed = v.DeferStack == nil
		case *ssa.RunDefers:
			armed = false
		}
	}
	return false
}
