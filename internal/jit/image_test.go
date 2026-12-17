//go:build darwin && arm64

package jit

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func testImage(t *testing.T, runner string, p Program) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "game image.llgo")
	if err := p.WriteImage(path, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(p.Archives[0])) {
		t.Fatal("stored a build-time archive path")
	}
	// The image must survive losing the original archive and a failed update.
	if err := os.Remove(p.Archives[0]); err != nil {
		t.Fatal(err)
	}
	if err := p.WriteImage(path, false); err == nil {
		t.Fatal("packed a missing archive")
	}
	run := func(t *testing.T, want int, diagnostic string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), runner, "--image", path, "--", "demo")
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != want || !strings.Contains(string(out), diagnostic) {
			t.Fatalf("exit %v, want %d and %q: %s", err, want, diagnostic, out)
		}
	}
	run(t, 42, "")
	for _, tc := range []struct {
		name string
		edit func([]byte) []byte
		want string
	}{
		{"truncation", func(b []byte) []byte { return b[:10] }, "truncated"},
		{"corruption", func(b []byte) []byte { b[0] ^= 1; return b }, "checksum"},
		{"wrong target", func(b []byte) []byte {
			return checksum(bytes.Replace(b, []byte("arm64"), []byte("amd64"), 1))
		}, "incompatible"},
		{"trailing bytes", func(b []byte) []byte { return checksum(append(b, 0)) }, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, tc.edit(bytes.Clone(data)), 0600); err != nil {
				t.Fatal(err)
			}
			run(t, 1, tc.want)
		})
	}
}

func checksum(data []byte) []byte {
	payload := data[:len(data)-sha256.Size]
	sum := sha256.Sum256(payload)
	return append(payload, sum[:]...)
}

// Exercise both callback directions without installing SPX or Godot. The host
// calls the registered guest function after gdspx_init has returned.
func TestSPXExtension(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "gdspx.dylib")
	tool(t, "", "sh", "runner/build.sh", "--spx", lib)
	client := filepath.Join(dir, "host")
	tool(t, `
#include <dlfcn.h>
#include <stdint.h>
#include <stdio.h>
static int called;
static void resolver(void *lib) { called = lib == &called; }
int main(int argc, char **argv) {
  void *lib = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
  if (!lib) { puts(dlerror()); return 1; }
  uint8_t (*init)(uintptr_t, void *, void *) = dlsym(lib, "gdspx_init");
  int (*callback)(int) = 0;
  if (!init || !init((uintptr_t)resolver, &called, &callback)) return 2;
  if (!called || !callback || callback(40) != 42) return 3;
  return 0;
}`, "clang", "-x", "c", "-", "-o", client)
	image := filepath.Join(dir, "game.llgo")
	p := Program{GCInit: "prepare_gc", Entry: []byte(`
@ready = global i32 0
define void @prepare_gc() { ret void }
define void @GC_add_roots(ptr, ptr) { ret void }
define i32 @main(i32, ptr) {
  store i32 2, ptr @ready
  ret i32 0
}
declare i32 @frame(i32)
define i8 @gdspx_init(i64 %resolver, ptr %lib, ptr %config) {
  %fn = inttoptr i64 %resolver to ptr
  call void %fn(ptr %lib)
  store ptr @frame, ptr %config
  ret i8 1
}`), Main: []byte(`
@ready = external global i32
define i32 @frame(i32 %n) {
  %value = load i32, ptr @ready
  %result = add i32 %value, %n
  ret i32 %result
}`)}
	if err := p.WriteImage(image, true); err != nil {
		t.Fatal(err)
	}
	tool(t, "", client, lib)
	for _, spx := range []bool{false, true} {
		p.Entry = []byte("define i32 @main(i32, ptr) { ret i32 0 }")
		if err := p.WriteImage(image, spx); err != nil {
			t.Fatal(err)
		}
		want := "incompatible LLGo image"
		if spx {
			want = "incompatible gdspx_init"
		}
		cmd := exec.CommandContext(t.Context(), client, lib)
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), want) {
			t.Fatalf("expected %q, got %v\n%s", want, err, out)
		}
	}
}
