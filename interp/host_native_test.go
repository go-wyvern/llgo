//go:build darwin && arm64 && cgo && !ios && !llgo

package interp_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xgo-dev/llgo/interp"
)

func TestNativeHostPackage(t *testing.T) {
	const path = "example.org/engine/v4/link"
	const helper = `package engine
type Score int
const Start Score = 6
func (s Score) Apply(ok bool, callback func(string, int)) error {
	name, n, err := Scale("host-", int(s), 1.5, ok)
	if err == nil { callback(string(name), n) }
	return err
}
`
	const script = `package main
import "example.org/engine/v4"
func main() {
	var name string
	var score int
	record := func(id string, n int) { name, score = id, n }
	if err := engine.Start.Apply(true, record); err != nil { panic(err) }
	err := engine.Start.Apply(false, record)
	if err == nil { panic("missing host error") }
	println(name, score, err.Error())
}
`
	build := nativeContext(t)
	var out bytes.Buffer
	build.Stdout, build.Stderr = &out, &out
	bind := func(ctx *interp.Context, id string, source []byte) *atomic.Int32 {
		t.Helper()
		var calls atomic.Int32
		scale := func(prefix string, n int, factor float64, ok bool) ([]byte, int, error) {
			calls.Add(1)
			if !ok {
				return nil, 0, errors.New("denied")
			}
			return []byte(prefix + id), int(float64(n) * factor), nil
		}
		if err := ctx.RegisterPackage(interp.HostPackage{
			Path: path, ImportPath: "example.org/engine/v4", Name: "engine",
			Source: source, Funcs: map[string]any{"Scale": scale},
		}); err != nil {
			t.Fatal(err)
		}
		return &calls
	}
	calls := bind(build, "source", []byte(helper))
	ir, err := build.CompileIR("main.go", []byte(script))
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 || out.Len() != 0 {
		t.Fatalf("CompileIR executed the script: %d calls, %q", calls.Load(), out.String())
	}
	file := filepath.Join(t.TempDir(), "game.llgo")
	if err := os.WriteFile(file, ir, 0644); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	// The image retains the guest helper. Each host supplies its own closure.
	fresh := func() *interp.Context {
		out.Reset()
		ctx := interp.NewContext()
		ctx.Dir, ctx.Runner = filepath.Dir(file), build.Runner
		ctx.Stdout, ctx.Stderr = &out, &out
		return ctx
	}
	for _, id := range []string{"a", "b"} {
		ctx := fresh()
		bound := bind(ctx, id, nil)
		code, err := ctx.RunIR(saved)
		if err != nil || code != 0 || bound.Load() != 2 || out.String() != "host-"+id+" 9 denied\n" {
			t.Fatalf("RunIR %s: %d, %v, %d calls, %q", id, code, err, bound.Load(), out.String())
		}
	}
	if _, err := fresh().RunIR(saved); err == nil || !strings.Contains(err.Error(), path+".Scale") {
		t.Fatalf("missing host package: %v", err)
	}
	wrong := fresh()
	if err := wrong.RegisterPackage(interp.HostPackage{
		Path: path, Name: "engine", Funcs: map[string]any{"Scale": func(int) int { return 0 }},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := wrong.RunIR(saved); err == nil || !strings.Contains(err.Error(), "incompatible host function") {
		t.Fatalf("incompatible host signature: %v", err)
	}

	i, err := build.LoadInterp("main.go", script)
	if err != nil {
		t.Fatal(err)
	}
	defer i.UnsafeRelease()
	for run := 1; run <= 2; run++ {
		out.Reset()
		code, err := build.RunInterp(i, "main.go", nil)
		if err != nil || code != 0 || calls.Load() != int32(2*run) || out.String() != "host-source 9 denied\n" {
			t.Fatalf("RunInterp %d: %d, %v, %d calls, %q", run, code, err, calls.Load(), out.String())
		}
	}
}

func TestHostCallback(t *testing.T) {
	ctx := nativeContext(t)
	var out bytes.Buffer
	ctx.Stdout, ctx.Stderr = &out, &out
	var calls atomic.Int32
	add := func(n int) int {
		if calls.Add(1) == 1 {
			panic("nested host failure")
		}
		return n + 1
	}
	twice := func(f func(int) (int, error)) (int, error) {
		if f == nil {
			return -1, nil
		}
		n, err := f(2)
		if err != nil {
			return 0, err
		}
		return f(n)
	}
	if err := ctx.RegisterPackage(interp.HostPackage{
		Path: "example.org/engine/v4", Name: "engine",
		Funcs: map[string]any{"Add": add, "Twice": twice},
	}); err != nil {
		t.Fatal(err)
	}
	ir, err := ctx.CompileIR("main.go", []byte(`package main
import (
	"errors"
	"example.org/engine/v4"
)
func main() {
	if n, err := engine.Twice(nil); n != -1 || err != nil { panic("nil callback") }
	state := 0
	result, err := engine.Twice(func(n int) (int, error) {
		state = engine.Add(state + n)
		if state > 3 { return state, errors.New("stop") }
		return state, nil
	})
	if err == nil { panic("missing callback error") }
	println(result, state, err.Error())
}
`))
	if err != nil {
		t.Fatal(err)
	}

	// A nested host panic must end the run without poisoning the next one.
	runCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ctx.RunContext = runCtx
	if _, err := ctx.RunIR(ir); err == nil || !strings.Contains(err.Error(), "nested host failure") || runCtx.Err() != nil || calls.Load() != 1 {
		t.Fatalf("nested panic: %v, %d calls, %q", err, calls.Load(), out.String())
	}
	out.Reset()
	code, err := ctx.RunIR(ir)
	if err != nil || code != 0 || calls.Load() != 3 || out.String() != "7 7 stop\n" {
		t.Fatalf("callback: %d, %v, %d calls, %q", code, err, calls.Load(), out.String())
	}
}

func TestHostLifetime(t *testing.T) {
	ctx := nativeContext(t)
	var out bytes.Buffer
	ctx.Stdout, ctx.Stderr = &out, &out
	if err := ctx.RegisterPackage(interp.HostPackage{
		Path: "host", Name: "host", Funcs: map[string]any{
			"Visit": func(f func()) { f() },
			"Stop":  runtime.Goexit,
			"Ready": func() bool { return true },
		},
	}); err != nil {
		t.Fatal(err)
	}
	i, err := ctx.LoadInterp("main.go", `package main
import ("host";"os")
func main(){
    os.Clearenv()
    switch os.Args[1] {
    case "exit": host.Visit(func(){os.Exit(257)})
    case "panic": host.Visit(func(){panic("guest failure")})
    case "stop":
        defer func(){recover();for{}}()
        host.Stop()
    case "parallel":
        done:=make(chan bool,4)
        for i:=0;i<4;i++ { go func(){ var ok bool; host.Visit(func(){ok=host.Ready()}); done<-ok }() }
        for i:=0;i<4;i++ {if !<-done {panic("not ready")}}
    }
}
`)
	if err != nil {
		t.Fatal(err)
	}
	defer i.UnsafeRelease()
	runCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ctx.RunContext = runCtx
	for _, tc := range []struct {
		mode       string
		code       int
		diagnostic string
	}{
		{"exit", 257, ""}, {"panic", 0, "guest failure"}, {"stop", 0, "without returning"}, {"parallel", 0, ""},
	} {
		out.Reset()
		code, err := ctx.RunInterp(i, "main.go", []string{tc.mode})
		if tc.diagnostic != "" {
			if err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("%s: %d, %v, %s", tc.mode, code, err, &out)
			}
		} else if err != nil || code != tc.code {
			t.Fatalf("%s: %d, %v, %s", tc.mode, code, err, &out)
		}
	}
}
