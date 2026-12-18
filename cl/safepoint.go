/*
 * Copyright (c) 2026 The XGo Authors (xgo.dev). All rights reserved.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package cl

import (
	"strings"

	"github.com/xgo-dev/llgo/internal/safepointplan"
	llssa "github.com/xgo-dev/llgo/ssa"
	"golang.org/x/tools/go/ssa"
)

func (p *context) prepareCooperativeSafepoints(fn *ssa.Function, isCgo bool) {
	p.safepointEntry = false
	p.safepoints = nil
	if p.options.DisableSafepoints || !p.prog.CooperativeSafepointsEnabled() || fn == nil || len(fn.Blocks) == 0 ||
		isCgo || hasFuncDirective(fn, "go:nosplit") {
		return
	}
	// Package-less SSA wrappers only forward into a declared function and may
	// represent runtime helpers, so the declared function owns the poll.
	if path := safepointPackagePath(fn); path == "" || excludeSafepointPackage(path) {
		return
	}
	p.safepoints = safepointplan.Backedges(fn)
	p.safepointEntry = true
	// A small, bounded call tree cannot starve the single JS worker. Avoid
	// turning scalar conversions and type switches into suspendable calls.
	// Loops, indirect calls and recursion keep their normal polling policy.
	if len(p.safepoints) == 0 && !p.options.ShadowStack && !p.options.DebuggerFrames &&
		p.prog.LogicalGoroutineLocalityEnabled() && !p.prog.ThreadLocalGCRootsEnabled() &&
		p.prog.Target() != nil && p.prog.Target().GOOS == "js" && p.prog.Target().GOARCH == "wasm" {
		p.safepointEntry = p.boundedCallCost(fn, 768, 6) < 0
	}
}

// boundedCallCost returns the remaining package-local budget or -1 for unbounded
// work. Count repeated calls separately. Generic instances and synthetic
// wrappers may call back into this package and must retain a poll.
// A finite depth bound also rejects mutual recursion without a visited set.
func (p *context) boundedCallCost(fn *ssa.Function, budget, depth int) int {
	if depth == 0 || fn == nil || len(fn.Blocks) == 0 {
		return -1
	}
	if !smallPollRegion(fn) {
		return -1
	}
	for _, block := range fn.Blocks {
		budget -= len(block.Instrs)
		if budget < 0 {
			return -1
		}
		for _, instr := range block.Instrs {
			switch call := instr.(type) {
			case *ssa.Go, *ssa.Defer:
				return -1
			case *ssa.Call:
				if _, ok := call.Call.Value.(*ssa.Builtin); ok {
					continue
				}
				child := call.Call.StaticCallee()
				if child == nil || child.Pkg == nil || child.Origin() != nil || child.Synthetic != "" {
					return -1
				}
				// A replacement may turn a direct callee into an unbounded
				// call tree. Never use its current size to remove this poll.
				if p.editable[child] || (p.options.UpdateFunctions && child.Pkg == fn.Pkg) {
					return -1
				}
				// A loop has its own entry and backedge polls. Static Go
				// imports cannot form a cycle across package boundaries.
				if child.Pkg != fn.Pkg || !smallPollRegion(child) || len(safepointplan.Backedges(child)) != 0 {
					continue
				}
				budget = p.boundedCallCost(child, budget, depth-1)
				if budget < 0 {
					return -1
				}
			}
		}
	}
	return budget
}

// Larger functions always poll, so callers need not charge their bodies
// against the budget for an uninterrupted run of small helpers.
func smallPollRegion(fn *ssa.Function) bool {
	n := 0
	for _, block := range fn.Blocks {
		n += len(block.Instrs)
	}
	return n <= 96
}

func safepointPackagePath(fn *ssa.Function) string {
	for current := fn; current != nil; current = current.Parent() {
		if pkg := current.Package(); pkg != nil {
			return pkg.Pkg.Path()
		}
		if origin := current.Origin(); origin != nil {
			if pkg := origin.Package(); pkg != nil {
				return pkg.Pkg.Path()
			}
		}
	}
	return ""
}

func excludeSafepointPackage(path string) bool {
	// Runtime critical sections use the public typed atomic wrappers too.
	// Yielding at those method entries can suspend a G after its status has
	// changed to waiting or dead but before the context switch has completed.
	if path == "runtime" || path == "sync/atomic" || strings.HasPrefix(path, "internal/runtime/") {
		return true
	}
	runtimeModule := strings.TrimSuffix(llssa.PkgRuntime, "/internal/runtime")
	return path == runtimeModule || strings.HasPrefix(path, runtimeModule+"/")
}

func (p *context) isCooperativeSafepoint(instr ssa.Instruction) bool {
	_, ok := p.safepoints[instr]
	return ok
}

func (p *context) emitCooperativeSafepoint(b llssa.Builder) {
	b.Call(p.pkg.RuntimeFunc("CooperativeSafepoint"))
}
