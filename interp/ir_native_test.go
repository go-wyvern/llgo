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

	"github.com/xgo-dev/llgo/interp"
)

func TestIRRelease(t *testing.T) {
	if runner := os.Getenv("LLGO_TEST_IR_RUNNER"); runner != "" {
		ir, err := os.ReadFile("game.llgo")
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(ir, []byte("LLGOIR01")) {
			t.Fatal("expected an LLGo executable image")
		}
		ctx := interp.NewContext(interp.Interpreter)
		ctx.Target = interp.TargetLLI
		var out bytes.Buffer
		ctx.Runner, ctx.Stdout, ctx.Stderr = runner, &out, &out
		for _, input := range []string{"A", "B"} {
			if input == "B" {
				// Invalid compilation options must not affect replay.
				ctx.Mode, ctx.Target = interp.Interpreter|interp.JIT, "unknown"
			}
			out.Reset()
			code, err := ctx.Run(ir)
			want := "init main.go\nrun 1 " + input + "\n"
			if err != nil || code != 2 || out.String() != want {
				t.Fatalf("Run: %d, %v, got %q, want %q", code, err, out.String(), want)
			}
		}
		canceled, cancel := context.WithCancel(t.Context())
		ctx.RunContext = canceled
		cancel()
		if code, err := ctx.Run(ir); code != -1 || !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-canceled Run: %d, %v", code, err)
		}
		ctx.RunContext = t.Context()
		out.Reset()
		ir[len(ir)-1] ^= 1
		if _, err := ctx.Run(ir); err == nil || !strings.Contains(out.String(), "checksum") {
			t.Fatalf("corrupt image: %v, %q", err, out.String())
		}
		return
	}

	ctx := nativeContext(t)
	var out bytes.Buffer
	ctx.Stdin, ctx.Stdout, ctx.Stderr = nil, &out, &out
	if ir, err := ctx.CompileIR("bad.go", []byte("package main; func main(){missingFunc()}")); ir != nil || err == nil || !strings.Contains(err.Error(), "missingFunc") {
		t.Fatalf("type error: %d bytes, %v", len(ir), err)
	}
	src := []byte(`package main
import (
	"os"
	"example.org/script/helper"
)
func init() { println("init", os.Args[0]) }
func main() {
	var b [1]byte
	if n, err := os.Stdin.Read(b[:]); err != nil || n != 1 { panic("missing stdin") }
	println("run", helper.Next(), string(b[:]))
	os.Exit(2)
}
`)
	if err := os.WriteFile(filepath.Join(ctx.Dir, "script.go"), src, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(ctx.Dir, "helper"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ctx.Dir, "helper/count.go"), []byte(`package helper
var count int
func Next() int { count++; return count }
`), 0644); err != nil {
		t.Fatal(err)
	}
	ctx.Mode |= interp.JIT
	ir, err := ctx.Compile("script.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("guest ran during Compile: %q", out.String())
	}

	// Leave only the saved image and runner in the release directory.
	release := t.TempDir()
	if err := os.WriteFile(filepath.Join(release, "game.llgo"), ir, 0644); err != nil {
		t.Fatal(err)
	}
	runner := filepath.Join(release, "llgo-jit")
	if err := os.Rename(ctx.Runner, runner); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(ctx.Dir); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestIRRelease$")
	cmd.Dir = release
	cmd.Env = append(cmd.Environ(), "PATH=", "LLGO_ROOT=", "LLGO_TEST_IR_RUNNER="+runner)
	cmd.Stdin = strings.NewReader("AB")
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("replay in fresh process: %v\n%s", err, log)
	}
}
