package cl_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/xgo-dev/llgo/cl/cltest"
	llssa "github.com/xgo-dev/llgo/ssa"
)

func TestCompileCooperativeSafepoints(t *testing.T) {
	const src = `package main

func leaf(p *int) *int {
	return p
}

func loop(p *int, n int) *int {
	for n > 0 {
		n--
	}
	return p
}

//go:nosplit
func noPoll(p *int) *int {
	return p
}
`
	ir := cltest.CompileIREx(t, src, "safepoint.go", false, func(prog llssa.Program) {
		prog.EnableGCRoots(true)
		prog.EnableCooperativeSafepoints(true)
	})

	leaf := findLLVMFunction(t, ir, "leaf")
	if got := strings.Count(leaf, "CooperativeSafepoint"); got != 1 {
		t.Fatalf("leaf has %d safepoints, want 1:\n%s", got, leaf)
	}
	if !strings.Contains(leaf, `[1 x ptr]`) {
		t.Fatalf("leaf parameter is not rooted across the entry safepoint:\n%s", leaf)
	}

	loop := findLLVMFunction(t, ir, "loop")
	if got := strings.Count(loop, "CooperativeSafepoint"); got != 2 {
		t.Fatalf("loop has %d safepoints, want entry plus backedge:\n%s", got, loop)
	}
	if !strings.Contains(loop, `[1 x ptr]`) {
		t.Fatalf("loop parameter is not rooted across safepoints:\n%s", loop)
	}

	noPoll := findLLVMFunction(t, ir, "noPoll")
	if strings.Contains(noPoll, "CooperativeSafepoint") ||
		strings.Contains(noPoll, "llvm_gc_root_chain") {
		t.Fatalf("//go:nosplit function contains a safepoint or root frame:\n%s", noPoll)
	}
}

func TestCompileCooperativeSafepointsDisabled(t *testing.T) {
	const src = `package main
func loop(n int) {
	for n > 0 {
		n--
	}
}
`
	ir := cltest.CompileIREx(t, src, "safepoint_disabled.go", false, nil)
	if strings.Contains(ir, "CooperativeSafepoint") {
		t.Fatalf("disabled cooperative safepoints changed ordinary code:\n%s", ir)
	}
}

func findLLVMFunction(t *testing.T, ir, name string) string {
	t.Helper()
	pattern := regexp.MustCompile(`(?ms)^define [^{]*\.` + regexp.QuoteMeta(name) + `"?\([^)]*\).*?^\}`)
	body := pattern.FindString(ir)
	if body == "" {
		t.Fatalf("LLVM function %s not found:\n%s", name, ir)
	}
	return body
}

func TestBoundedWasmSafepoints(t *testing.T) {
	const src = `package main
func number(v int) bool { return v == 1 }
func wrap(v int) bool { return number(v) }
func loop(n int) { for n > 0 { n-- } }
func indirect(f func()) { f() }
func even(n int) bool { if n == 0 { return true }; return odd(n-1) }
func odd(n int) bool { if n == 0 { return false }; return even(n-1) }
func external()
func callExternal() { external() }
`
	ir := cltest.CompileIREx(t, src, "bounded.go", false, func(prog llssa.Program) {
		prog.Target().GOOS, prog.Target().GOARCH = "js", "wasm"
		prog.EnableGCRoots(true)
		prog.EnableLogicalGoroutineLocality(true)
		prog.EnableCooperativeSafepoints(true)
	})
	for name, want := range map[string]int{
		"number": 0, "wrap": 0, "loop": 2, "indirect": 1,
		"even": 1, "odd": 1, "callExternal": 1,
	} {
		body := findLLVMFunction(t, ir, name)
		if got := strings.Count(body, "CooperativeSafepoint"); got != want {
			t.Errorf("%s: got %d polls, want %d:\n%s", name, got, want, body)
		}
	}
}
