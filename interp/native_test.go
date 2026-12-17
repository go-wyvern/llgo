//go:build darwin && arm64 && cgo && !ios && !llgo

package interp_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xgo-dev/llgo/interp"
)

func nativeContext(t *testing.T) *interp.Context {
	t.Helper()
	if testing.Short() {
		t.Skip("builds a native runner and LLGo programs")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLGO_ROOT", root)
	ctx := interp.NewContext(interp.SupportMultipleInterp | interp.EnableCachedReg)
	ctx.Dir = t.TempDir()
	ctx.Runner = filepath.Join(ctx.Dir, "llgo-jit")
	cmd := exec.CommandContext(t.Context(), "sh", "../internal/jit/runner/build.sh", ctx.Runner)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build runner: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(ctx.Dir, "go.mod"), []byte("module example.org/script\n\ngo 1.27.0\n"), 0644); err != nil {
		t.Fatal(err)
	}

	return ctx
}

func TestNativeInterp(t *testing.T) {
	ctx := nativeContext(t)
	var out bytes.Buffer
	ctx.Stdout, ctx.Stderr = &out, &out
	const name = "main.go"
	// A failed compile returns its diagnostic and does not poison the next load.
	if status, err := ctx.RunFile(name, "package main; func main(){println(undefinedSymbol)}", nil); status != 2 || err == nil || !strings.Contains(err.Error(), "undefinedSymbol") {
		t.Fatalf("bad script: %d %v", status, err)
	}
	pkg, err := ctx.LoadFile(name, []byte(`package main
import "os"
func init() { println("init", os.Args[0]) }
func main() { println("main", len(os.Args), os.Args[1], os.Args[2]) }
`))
	if err != nil {
		t.Fatal(err)
	}
	i, err := ctx.NewInterp(pkg)
	if err != nil {
		t.Fatal(err)
	}
	defer i.UnsafeRelease()
	if out.Len() != 0 {
		t.Fatalf("guest ran before RunInterp: %q", out.String())
	}
	code, err := ctx.RunInterp(i, "my script", []string{"one", "two"})
	if err != nil || code != 0 || out.String() != "init my script\nmain 3 one two\n" {
		t.Fatalf("RunInterp: %d, %v\n%s", code, err, &out)
	}
	out.Reset()
	if code, err := ctx.RunInterp(i, "again", []string{"3", "4"}); code != 0 || err != nil || out.String() != "init again\nmain 3 3 4\n" {
		t.Fatalf("fresh run: %d, %v, %q", code, err, out.String())
	}
	i.UnsafeRelease()
	i.UnsafeRelease()
	if _, err := ctx.RunInterp(i, "my script", nil); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("RunInterp after release: %v", err)
	}

	// Reuse the filename and context with different source.
	out.Reset()
	if err := os.Mkdir(filepath.Join(ctx.Dir, "helper"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ctx.Dir, "helper/message.go"), []byte(`package helper
const Message = "updated"
`), 0644); err != nil {
		t.Fatal(err)
	}
	code, err = ctx.RunFile(name, []byte(`package main
import (
 "os"
 "example.org/script/helper"
)
func main() {
 println(helper.Message, os.Args[0], os.Args[1])
	os.Exit(7)
}
`), []string{"again"})
	if err != nil || code != 7 || out.String() != "updated main.go again\n" {
		t.Fatalf("RunFile exit: %d, %v\n%s", code, err, &out)
	}
	out.Reset()
	signals, err := ctx.LoadInterp(name, `package main
import "os"
func main(){
 if len(os.Args)>1 {
  if os.Getenv("LLGO_JIT_EXIT_FD")!="" {panic("leaked control variable")}
  os.Clearenv()
  println("panic: ordinary output")
  switch os.Args[1] {
  case "two": os.Exit(2)
  case "negative":os.Exit(-2)
  case "large":os.Exit(256)
  }
 }
 panic("script failed")
}
`)
	if err != nil {
		t.Fatal(err)
	}
	defer signals.UnsafeRelease()
	for arg, want := range map[string]int{"two": 2, "negative": -2, "large": 256} {
		if got, err := ctx.RunInterp(signals, name, []string{arg}); got != want || err != nil {
			t.Fatalf("exit %s: %d %v", arg, got, err)
		}
	}
	out.Reset()
	code, err = ctx.RunInterp(signals, name, nil)
	if code != 2 || err == nil || !bytes.Contains(out.Bytes(), []byte("panic: script failed")) {
		t.Fatalf("RunInterp panic: %d, %v\n%s", code, err, &out)
	}
}

type readySignal chan struct{}

func (s readySignal) Write(p []byte) (int, error) {
	select {
	case s <- struct{}{}:
	default:
	}
	return len(p), nil
}

func TestInterrupt(t *testing.T) {
	ctx := nativeContext(t)
	ready := make(readySignal, 1)
	ctx.Stdout, ctx.Stderr = ready, ready
	i, err := ctx.LoadInterp("main.go", `package main
import "os"
func main() {if len(os.Args)>1 {println("ready"); for {}}}
`)
	if err != nil {
		t.Fatal(err)
	}
	defer i.UnsafeRelease()
	runCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ctx.RunContext = runCtx
	done := make(chan error, 1)
	go func() { _, err := ctx.RunInterp(i, "app", []string{"loop"}); done <- err }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("early exit: %v", err)
	case <-ctx.RunContext.Done():
		t.Fatal(ctx.RunContext.Err())
	}
	if _, err := ctx.RunInterp(i, "app", nil); err == nil {
		t.Fatal("accepted overlapping runs")
	}
	i.Abort()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("abort: %v", err)
	}
	if code, err := ctx.RunInterp(i, "app", nil); code != 0 || err != nil {
		t.Fatalf("rerun after abort: %d %v", code, err)
	}
}
