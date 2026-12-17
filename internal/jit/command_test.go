//go:build darwin && arm64

package jit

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
)

func tool(t *testing.T, input, name string, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Stdin = strings.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %v\n%s", cmd.Args, err, &stderr)
	}
	return out
}

const callArchive = `
target triple = "arm64-apple-macosx"
declare i32 @archive_value(i32)
define i32 @main(i32 %argc, ptr %argv) {
  %answer = call i32 @archive_value(i32 7)
  ret i32 %answer
}`

// Record the actual addresses submitted to the collector. A constructor
// checks them before main and an exit handler checks the program stays mapped.
const rootProbe = `
extern int puts(const char *);
extern int atexit(void (*)(void));
extern long entry_slot, main_slot;
static long archive_slot;
static const long read_only = 42;
static int prepared, seen;
void prepare_gc(void) { ++prepared; }
void GC_add_roots(void *start, void *end) {
  unsigned long lo = (unsigned long)start, hi = (unsigned long)end;
  #define COVERS(p) (lo <= (unsigned long)(p) && (unsigned long)(p) < hi)
  if (prepared != 1 || lo >= hi || COVERS(&prepare_gc) || COVERS(&read_only)) seen |= 8;
  if (COVERS(&entry_slot)) seen |= 1;
  if (COVERS(&main_slot)) seen |= 2;
  if (COVERS(&archive_slot)) seen |= 4;
}
static void finish(void) { if (seen == 7) puts("alive"); }
int check_roots(void) { return seen == 7 && atexit(finish) == 0 ? 42 : 1; }
`

const rootEntry = `
@entry_slot = global i64 1
@result = internal global i32 0
@llvm.global_ctors = appending global [1 x {i32, ptr, ptr}] [{i32, ptr, ptr} {i32 65535, ptr @init, ptr null}]
declare i32 @check_roots()
define internal void @init() {
  %code = call i32 @check_roots()
  store i32 %code, ptr @result
  ret void
}
define i32 @main(i32, ptr) {
  %code = load i32, ptr @result
  ret i32 %code
}`

func TestRunner(t *testing.T) {
	dir := t.TempDir()
	runner := filepath.Join(dir, "llgo-jit")
	tool(t, "", "sh", "runner/build.sh", runner)
	config := os.Getenv("LLVM_CONFIG")
	if config == "" {
		config = "llvm-config"
	}
	bin := strings.TrimSpace(string(tool(t, "", config, "--bindir")))
	compile := func(name, source string) string {
		obj := filepath.Join(dir, name+".o")
		tool(t, source, filepath.Join(bin, "clang"), "-x", "c", "-c", "-", "-o", obj)
		return obj
	}
	// Pulling the unused member into the JIT would introduce a missing symbol.
	unused := compile("unused", "extern int missing(void); int unused(void) { return missing(); }")
	value := compile("value", "int archive_value(int x) { return x * 6; }")
	archive := filepath.Join(dir, "native archive.a")
	tool(t, "", filepath.Join(bin, "llvm-ar"), "rcs", archive, unused, value)
	alternate := filepath.Join(dir, "alternate.a")
	other := compile("other", "int archive_value(int x) { return x; }")
	tool(t, "", filepath.Join(bin, "llvm-ar"), "rcs", alternate, other)
	invalid := filepath.Join(dir, "invalid.a")
	if err := os.WriteFile(invalid, []byte("not an archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	roots := filepath.Join(dir, "roots.a")
	tool(t, "", filepath.Join(bin, "llvm-ar"), "rcs", roots, compile("roots", rootProbe))
	bitcode := tool(t, callArchive, filepath.Join(bin, "llvm-as"), "-o", "-", "-")

	for _, tc := range []struct {
		name      string
		module    []byte
		main      []byte
		gcInit    string
		libraries []string
		archives  []string
		status    int
		stdout    string
		wantErr   string
	}{
		{name: "IR", module: []byte(callArchive), archives: []string{archive}, status: 42},
		{name: "bitcode", module: bitcode, archives: []string{archive}, status: 42},
		{name: "two modules", module: bitcode, main: []byte("define i32 @archive_value(i32) { ret i32 42 }"), status: 42},
		{name: "roots before constructors", module: []byte(rootEntry), main: []byte("@main_slot = global i64 0"),
			gcInit: "prepare_gc", archives: []string{roots}, status: 42, stdout: "alive\n"},
		{name: "missing GC initializer", module: bitcode, archives: []string{archive}, gcInit: "missing_gc", status: 1, wantErr: "missing_gc"},
		{name: "missing collector", module: []byte("define void @prepare_gc() { ret void }\ndefine i32 @main(i32, ptr) { ret i32 0 }"),
			gcInit: "prepare_gc", status: 1, wantErr: "GC_add_roots"},
		{name: "invalid second module", module: bitcode, main: []byte("invalid IR"), status: 1, wantErr: "error:"},
		{name: "invalid split", main: bitcode, status: 1, wantErr: "invalid entry module size"},
		{name: "missing library", module: bitcode, libraries: []string{filepath.Join(dir, "missing.dylib")}, status: 1, wantErr: "missing.dylib"},
		{name: "archive order", module: []byte(callArchive), archives: []string{alternate, archive}, status: 7},
		{name: "missing symbol", module: []byte(callArchive), status: 1, wantErr: "archive_value"},
		{name: "missing archive", module: []byte(callArchive), archives: []string{filepath.Join(dir, "missing.a")}, status: 1, wantErr: "missing.a"},
		{name: "invalid archive", module: []byte(callArchive), archives: []string{invalid}, status: 1, wantErr: "invalid.a"},
		{name: "zero exit", module: []byte("define i32 @main(i32, ptr) { ret i32 0 }")},
		{name: "parse error", module: []byte("invalid IR"), status: 1, wantErr: "error:"},
		{name: "verifier error", module: []byte(`define i32 @main(i32, ptr) {
  %bad = add i32 %bad, 1
  ret i32 %bad
}`), status: 1, wantErr: "invalid LLVM module"},
		{name: "foreign target", module: []byte(`target triple = "wasm32-unknown-unknown"
define i32 @main(i32, ptr) { ret i32 0 }`), status: 1, wantErr: "incompatible"},
		{name: "missing entry", module: []byte("declare i32 @main(i32, ptr)"), status: 1, wantErr: "entry definition"},
		{name: "wrong ABI", module: []byte("define fastcc i32 @main(i32, ptr) { ret i32 0 }"), status: 1, wantErr: "entry definition"},
		{name: "wrong type", module: []byte("define void @main() { ret void }"), status: 1, wantErr: "entry definition"},
		{name: "host symbols and argv", status: 2, stdout: "demo\nhello world\n", module: []byte(`
declare i32 @puts(ptr)
define i32 @main(i32 %argc, ptr %argv) {
  %name = load ptr, ptr %argv
  call i32 @puts(ptr %name)
  %second = getelementptr ptr, ptr %argv, i64 1
  %arg = load ptr, ptr %second
  call i32 @puts(ptr %arg)
  ret i32 %argc
}`)},
		{name: "module lifetime", status: 42, stdout: "done\n", module: []byte(`
@code = internal global i32 0
@message = private constant [5 x i8] c"done\00"
@llvm.global_ctors = appending global [1 x {i32, ptr, ptr}] [{i32, ptr, ptr} {i32 65535, ptr @init, ptr null}]
@llvm.global_dtors = appending global [1 x {i32, ptr, ptr}] [{i32, ptr, ptr} {i32 65535, ptr @cleanup, ptr null}]
declare i32 @puts(ptr)
define internal void @init() {
  store i32 42, ptr @code
  ret void
}
define internal void @cleanup() {
  call i32 @puts(ptr @message)
  ret void
}
define i32 @main(i32, ptr) {
  %value = load i32, ptr @code
  ret i32 %value
}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			program := Program{Entry: tc.module, Main: tc.main, GCInit: tc.gcInit, Archives: tc.archives, Libraries: tc.libraries}
			cmd := program.Command(ctx, runner, "demo", "hello world")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || !exit.Exited() {
					t.Fatalf("runner failed: %v\n%s", err, &stderr)
				}
			}
			if got := cmd.ProcessState.ExitCode(); got != tc.status {
				t.Errorf("exit status %d, want %d\n%s", got, tc.status, &stderr)
			}
			if stdout.String() != tc.stdout {
				t.Errorf("stdout %q, want %q", &stdout, tc.stdout)
			}
			if tc.wantErr == "" && stderr.Len() != 0 {
				t.Errorf("unexpected stderr: %s", &stderr)
			} else if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("stderr %q, want diagnostic containing %q", stderr.String(), tc.wantErr)
			}
		})
	}

	t.Run("image", func(t *testing.T) {
		testImage(t, runner, Program{Entry: bitcode, Main: []byte("@value = global i32 1"), Archives: []string{archive}})
	})
}
