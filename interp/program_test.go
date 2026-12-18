package interp

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
)

func TestCompileStrategy(t *testing.T) {
	defaultTarget, jitTarget := "", ""
	if runtime.GOOS == "js" {
		defaultTarget, jitTarget = TargetLLI, TargetJSModule
	}
	for _, tc := range []struct {
		mode         Mode
		target, want string
	}{
		{Auto, "", defaultTarget},
		{Auto, TargetJSWasm, TargetJSWasm},
		{Auto, TargetJSModule, TargetJSModule},
		{Auto, TargetLLI, TargetLLI},
		{Interpreter, "", TargetLLI},
		{Interpreter, TargetJSModule, TargetLLI},
		{JIT, "", jitTarget},
		{JIT, TargetLLI, TargetJSModule},
		{JIT, TargetJSWasm, TargetJSModule},
		{JIT, TargetJSModule, TargetJSModule},
	} {
		c := NewContext(tc.mode, SupportMultipleInterp, EnableCachedReg)
		c.Target = tc.target
		if got, err := c.outputTarget(); err != nil || got != tc.want || c.Target != tc.target {
			t.Fatalf("mode %d target %q: got %q, %v, want %q", tc.mode, tc.target, got, err, tc.want)
		}
	}
	src := []byte("package main; func main(){}")
	for _, c := range []*Context{NewContext(Interpreter, JIT), NewContext(1), {Target: "unknown"}} {
		if code, err := c.Compile("main.go", src); err == nil || code != nil {
			t.Errorf("accepted Mode=%d Target=%q", c.Mode, c.Target)
		}
	}
}

func TestCompileInterpreter(t *testing.T) {
	c := NewContext(Interpreter, EnableCachedReg)
	const src = "package main; func main(){}"
	ir, err := c.Compile("main.go", []byte(src))
	if err != nil || !bytes.Contains(ir, []byte("main.main")) {
		t.Fatalf("Compile: %q, %v", ir, err)
	}
	if got, err := imageTarget(ir); err != nil || got != TargetLLI {
		t.Fatalf("IR: %q, %v", got, err)
	}
	legacy := NewContext()
	legacy.Target = TargetLLI
	want, err := legacy.CompileIR("main.go", []byte(src))
	if err != nil || !bytes.Equal(ir, want) {
		t.Fatalf("changed saved IR format: %v", err)
	}
	if _, err := c.Compile("bad.go", []byte("package main;func main(){missing()}")); err == nil || !strings.Contains(err.Error(), "bad.go:") {
		t.Fatalf("expected source error, got %v", err)
	}
}

func TestImageTarget(t *testing.T) {
	for _, tc := range []struct{ image, want string }{
		{"LLGOIR01", ""},
		{"LLGOWM01", TargetJSWasm},
		{"\x00asm\x01\x00\x00\x00", TargetJSModule},
		{"BC\xc0\xde", TargetLLI},
		{"\xde\xc0\x17\x0b", TargetLLI},
		{" \n; ModuleID = 'a'\r\n; comment\nsource_filename=\"a.go\"\n", TargetLLI},
		{"target datalayout = \"e-p:32:32\"", TargetLLI},
		{"@s = global i64 1", TargetLLI},
		{"define i64 @main.main() { ret i64 0 }", TargetLLI},
	} {
		if got, err := imageTarget([]byte(tc.image)); err != nil || got != tc.want {
			t.Errorf("image %q: got %q, %v, want %q", tc.image, got, err, tc.want)
		}
	}
}

func TestCompileCanceled(t *testing.T) {
	c := NewContext(Interpreter)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.RunContext = ctx
	if code, err := c.Compile("missing.go", nil); code != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Compile: %v, %v", code, err)
	}
}

func TestRunInvalidProgram(t *testing.T) {
	c := NewContext(Interpreter, JIT)
	c.Target = "unknown"
	for _, s := range []string{"", "; no program", " \r\n", "package main", "LLGOIR02", "BC", "\x00as", "targeting"} {
		if code, err := c.Run([]byte(s)); code != 2 || err == nil || !strings.Contains(err.Error(), "program format") {
			t.Errorf("Run(%q): %d, %v", s, code, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.RunContext = ctx
	if code, err := c.Run(nil); code != -1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Run: %d, %v", code, err)
	}
}
