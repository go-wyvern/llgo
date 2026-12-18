//go:build llgo && js && wasm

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

package wasmcontext

import (
	"unsafe"

	c "github.com/xgo-dev/llgo/runtime/internal/clite"
	"github.com/xgo-dev/llgo/runtime/internal/clite/emscripten"
)

type Entry = emscripten.FiberEntry

var stacks stackCache

// Context wraps the Emscripten Fiber ABI used by JavaScript hosts.
type Context struct {
	fiber         emscripten.Fiber
	stack         unsafe.Pointer
	stackSize     uintptr
	asyncifyStack unsafe.Pointer
	asyncifySize  uintptr
}

func (ctx *Context) Init(entry Entry, arg unsafe.Pointer, stackSize uintptr, alloc func(uintptr) unsafe.Pointer, free func(unsafe.Pointer)) bool {
	var pair stackPair
	if reuseStacks {
		if stackSize == 0 {
			stackSize = defaultStackSize
		}
		stackSize = alignStackSize(stackSize)
		pair = stacks.take(stackSize)
	}
	if pair.stack != nil {
		ctx.stack, ctx.stackSize = pair.stack, stackSize
		ctx.asyncifyStack, ctx.asyncifySize = pair.asyncify, asyncifyStackSize(stackSize)
	} else {
		var ok bool
		ctx.stack, ctx.stackSize, ctx.asyncifyStack, ctx.asyncifySize, ok = allocStorage(stackSize, alloc, free)
		if !ok {
			return false
		}
	}
	emscripten.FiberInit(
		&ctx.fiber,
		entry,
		arg,
		ctx.stack,
		ctx.stackSize,
		ctx.asyncifyStack,
		ctx.asyncifySize,
	)
	return true
}

func (ctx *Context) InitCurrent(alloc func(uintptr) unsafe.Pointer) bool {
	asyncifyStack := alloc(defaultAsyncifyStackSize)
	if asyncifyStack == nil {
		return false
	}
	ctx.asyncifyStack = asyncifyStack
	ctx.asyncifySize = defaultAsyncifyStackSize
	emscripten.FiberInitCurrent(&ctx.fiber, asyncifyStack, defaultAsyncifyStackSize)
	return true
}

// ResetCurrent rebinds an existing system context to a fresh host callback
// entry. The Asyncify stack allocation remains owned by ctx.
func (ctx *Context) ResetCurrent() {
	emscripten.FiberInitCurrent(&ctx.fiber, ctx.asyncifyStack, defaultAsyncifyStackSize)
}

func (ctx *Context) Close(free func(unsafe.Pointer)) {
	// Retired fiber storage can remain reachable after its explicit root is
	// released. Clear saved Go pointers so a later conservative scan cannot
	// keep objects from a finished goroutine alive indefinitely.
	if ctx.stack != nil {
		c.Memset(ctx.stack, 0, ctx.stackSize)
	}
	if ctx.asyncifyStack != nil {
		c.Memset(ctx.asyncifyStack, 0, ctx.asyncifySize)
	}
	if !reuseStacks || !stacks.put(stackPair{ctx.stack, ctx.asyncifyStack}, ctx.stackSize, ctx.asyncifySize) {
		freeStorage(ctx.stack, ctx.asyncifyStack, free)
	}
	*ctx = Context{}
}

// CachedStack reports whether the single worker owns a cleared, idle stack.
// It must only be called with that worker stopped for collection.
func CachedStack(ptr unsafe.Pointer) bool {
	return reuseStacks && stacks.contains(ptr)
}
