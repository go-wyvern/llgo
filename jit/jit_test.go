//go:build darwin && arm64

package jit_test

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

	"github.com/xgo-dev/llgo/jit"
)

type notify chan struct{}

func (n notify) Write(data []byte) (int, error) {
	select {
	case n <- struct{}{}:
	default:
	}
	return len(data), nil
}

func TestProgram(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a native runner and LLGo programs")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLGO_ROOT", root)
	work := t.TempDir()
	c := jit.NewContext()
	c.Dir, c.Runner = work, filepath.Join(work, "llgo-jit")
	cmd := exec.CommandContext(t.Context(), "sh", "../internal/jit/runner/build.sh", c.Runner)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for name, src := range map[string]string{
		"go.mod": "module example.org/game\n\ngo 1.27.0\n",
		"host/host.go": `package host
type Sprite struct { X int }
func (s *Sprite) Step(n int) { s.X += n }
func Frame(f func(*Sprite)) int {
	s := &Sprite{X:2}
	f(s)
	return s.X
}`,
	} {
		path := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	t.Run("library", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "library.llgo")
		if err := c.BuildLibrary("library.go", []byte(`package main
//export add
func add(x,y int32) int32 { return x+y }
func main() {panic("library called main")}
`), path); err != nil {
			t.Fatal(err)
		}
		// Never run a library under the standalone startup contract.
		cmd := exec.CommandContext(t.Context(), c.Runner, "--image", path, "--", "library")
		if log, err := cmd.CombinedOutput(); err == nil || !bytes.Contains(log, []byte("incompatible LLGo image")) {
			t.Fatalf("library in executable runner: %v: %s", err, log)
		}
	})
	program, err := c.Build("main.go", []byte(`package main
import ("os"; "example.org/game/host")
func main() {
	if os.Args[1] == "panic" { panic("host test") }
	n := 40
	println(os.Args[1], host.Frame(func(s *host.Sprite) { s.Step(n) }))
}`))
	if err != nil {
		t.Fatal(err)
	}
	defer program.Close()
	if _, err := os.Stat(filepath.Join(work, "main.go")); !os.IsNotExist(err) {
		t.Fatalf("build changed source directory: %v", err)
	}
	for i := 0; i < 2; i++ {
		out.Reset()
		if code, err := program.Run("answer"); err != nil || code != 0 || out.String() != "answer 42\n" {
			t.Fatalf("run %d: %d, %v\n%s", i, code, err, &out)
		}
		program.Shutdown()
	}
	out.Reset()
	var exit *exec.ExitError
	if code, err := program.Run("panic"); code != 2 || !errors.As(err, &exit) || !strings.Contains(out.String(), "panic: host test") {
		t.Fatalf("panic: %d, %v\n%s", code, err, &out)
	}
	image := filepath.Join(t.TempDir(), "saved.llgo")
	if err := program.Save(image); err != nil {
		t.Fatal(err)
	}
	if err := program.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := program.Run(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("run after close: %v", err)
	}

	ready := make(notify, 1)
	c.Stdout, c.Stderr = ready, ready
	loop, err := c.Build("loop.go", []byte(`package main
func main() { println("ready"); for {} }`))
	if err != nil {
		t.Fatal(err)
	}
	defer loop.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := loop.RunContext(ctx)
		done <- err
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("unexpected exit: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := loop.Run(); err == nil {
		t.Fatal("concurrent execution accepted")
	}
	loop.Shutdown()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("shutdown: %v", err)
	}

	c.Dir, c.Stdout, c.Stderr = t.TempDir(), &out, &out
	t.Setenv("PATH", "")
	t.Setenv("LLGO_ROOT", "")
	out.Reset()
	saved, err := c.Load(image)
	if err != nil {
		t.Fatal(err)
	}
	if code, err := saved.Run("loaded"); err != nil || code != 0 || out.String() != "loaded 42\n" {
		t.Fatalf("replay: %d, %v\n%s", code, err, &out)
	}
	if err := saved.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(image); err != nil {
		t.Fatal(err)
	}
}

// Echo the runner arguments without compiling or executing an image.
func TestRunAs(t *testing.T) {
	var out bytes.Buffer
	c := jit.NewContext()
	c.Runner, c.Stdout = "/bin/echo", &out
	image, err := filepath.Abs("jit.go")
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Load(image)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, name := range []string{"my script", ""} {
		out.Reset()
		code, err := p.RunAs(t.Context(), name, "one", "two")
		if code != 0 || err != nil || out.String() != "--image "+image+" -- "+name+" one two\n" {
			t.Fatalf("RunAs(%q): %d, %v, %q", name, code, err, out.String())
		}
	}
	out.Reset()
	if code, err := p.Run("again"); code != 0 || err != nil || out.String() != "--image "+image+" -- jit.go again\n" {
		t.Fatalf("Run: %d, %v, %q", code, err, out.String())
	}

	c.Runner = filepath.Join(t.TempDir(), "missing")
	missing, err := c.Load(image)
	if err != nil {
		t.Fatal(err)
	}
	defer missing.Close()
	if code, err := missing.RunAs(t.Context(), "script"); code != -1 || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing runner: %d, %v", code, err)
	}
}
