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
	path := filepath.Join(t.TempDir(), "program image.llgo")
	if err := p.WriteImage(path, Executable); err != nil {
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
	if err := p.WriteImage(path, Executable); err == nil {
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

// Exercise a host-defined export and a callback that survives the call.
func TestLibrary(t *testing.T) {
	dir := t.TempDir()
	client := filepath.Join(dir, "host")
	tool(t, "", "sh", "runner/build.sh", client, "testdata/host.cpp")
	config := os.Getenv("LLVM_CONFIG")
	if config == "" {
		config = "llvm-config"
	}
	bin := strings.TrimSpace(string(tool(t, "", config, "--bindir")))
	rt := strings.TrimSpace(string(tool(t, "", filepath.Join(bin, "clang"), "--print-file-name=liborc_rt_osx.a")))
	tool(t, "", "cp", rt, dir)
	image := filepath.Join(dir, "library.llgo")
	p := Program{GCInit: "prepare_gc", Entry: []byte(`
@ready = global i32 0
define void @prepare_gc() { ret void }
define void @GC_add_roots(ptr, ptr) { ret void }
define i32 @main(i32, ptr) {
  store i32 2, ptr @ready
  ret i32 0
}
declare i32 @add(i32)
define void @register_callback(ptr %notify, ptr %out) {
 call void %notify()
 store ptr @add, ptr %out
 ret void
}`), Main: []byte(`
@ready = external global i32
define i32 @add(i32 %n) {
  %value = load i32, ptr @ready
  %result = add i32 %value, %n
  ret i32 %result
}`)}
	if err := p.WriteImage(image, Library); err != nil {
		t.Fatal(err)
	}
	tool(t, "", client, image)
	for _, kind := range []ImageKind{Executable, Library} {
		p.Entry = []byte("define i32 @main(i32, ptr) { ret i32 0 }\ndefine i32 @register_callback() { ret i32 1 }")
		if err := p.WriteImage(image, kind); err != nil {
			t.Fatal(err)
		}
		want := "incompatible LLGo image"
		if kind == Library {
			want = "invalid register_callback export"
		}
		cmd := exec.CommandContext(t.Context(), client, image)
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), want) {
			t.Fatalf("expected %q, got %v\n%s", want, err, out)
		}
	}
}

func TestInvalidImageKind(t *testing.T) {
	for _, kind := range []ImageKind{Library, ImageKind(2)} {
		if err := (Program{}).WriteImage(filepath.Join(t.TempDir(), "bad.llgo"), kind); err == nil {
			t.Errorf("accepted kind %d without a GC initializer", kind)
		}
	}
}
