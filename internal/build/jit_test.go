//go:build darwin && arm64

package build

import (
	"bytes"
	stdcontext "context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/xgo-dev/llgo/internal/env"
)

func buildJITRunner(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the native ORC runner and a complete LLGo program")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLGO_ROOT", root)
	t.Setenv(llgoBuildCache, "1")
	cache, old := t.TempDir(), cacheRootFunc
	cacheRootFunc = func() string { return cache }
	t.Cleanup(func() { cacheRootFunc = old })

	runner := filepath.Join(t.TempDir(), "llgo-jit")
	cmd := exec.CommandContext(t.Context(), "sh", "../jit/runner/build.sh", runner)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build runner: %v\n%s", err, out)
	}
	return runner
}

func TestJITPipeline(t *testing.T) {
	runner := buildJITRunner(t)
	const source = `package main
import "example.com/multibuild/dep"
func init() { println("main.init") }
func main() { println("main", dep.Answer()) }
`
	dir := writeMultiBuildModule(t, map[string]string{
		"main.go": source,
		"dep/dep.go": `package dep
func init() { println("dep.init") }
func Answer() int { return 42 }
`,
	})
	mainFile := filepath.Join(dir, "main.go")
	run := func(warm bool, want string) {
		t.Helper()
		var output bytes.Buffer
		ctx, cancel := stdcontext.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		conf, err := newJITConfig(ctx, runner, &output, &output)
		if err != nil {
			t.Fatal(err)
		}
		conf.BuildTrace = filepath.Join(t.TempDir(), "trace.json")
		pkgs, err := Build(Invocation{Dir: dir, Args: []string{"."}, Config: conf})
		if err != nil {
			t.Fatalf("JIT: %v\n%s", err, &output)
		}
		if got := output.String(); got != want {
			t.Fatalf("JIT output = %q, want %q", got, want)
		}
		main := findPkg(pkgs, "example.com/multibuild")
		dep := findPkg(pkgs, "example.com/multibuild/dep")
		if main == nil || main.CacheHit || main.ArchiveFile != "" {
			t.Fatal("expected fresh main bitcode without an archive")
		}
		if dep == nil || dep.ArchiveFile == "" || dep.CacheHit != warm {
			t.Fatalf("expected dependency archive with cache hit = %v", warm)
		}
		data, err := os.ReadFile(conf.BuildTrace)
		if err != nil {
			t.Fatal(err)
		}
		var events []buildTraceEvent
		if err := json.Unmarshal(data, &events); err != nil {
			t.Fatal(err)
		}
		jit := false
		for _, event := range events {
			if strings.HasPrefix(event.Name, "link ") || strings.HasPrefix(event.Name, "entry object ") {
				t.Fatalf("unexpected AOT step %q", event.Name)
			}
			jit = jit || event.Name == "jit example.com/multibuild"
		}
		if !jit {
			t.Fatal("missing JIT run in build trace")
		}
	}

	const want = "dep.init\nmain.init\nmain 42\n"
	run(false, want)
	run(true, want)

	conf := NewDefaultConf(ModeBuild)
	conf.PCLNMode, conf.PCLNModeSet = PCLNNone, true
	conf.OutFile = filepath.Join(t.TempDir(), "aot")
	if _, err := Build(Invocation{Dir: dir, Args: []string{"."}, Config: conf}); err != nil {
		t.Fatal(err)
	}
	assertBuiltProgram(t, conf.OutFile, strings.TrimSpace(want))

	writeFile(t, mainFile, strings.Replace(source, "dep.Answer()", "dep.Answer()+1", 1))
	run(true, "dep.init\nmain.init\nmain 43\n")

	// Pull in the real runtime.init and syscall.init from archives.
	writeFile(t, mainFile, `package main
import "fmt"
func main() { fmt.Println("ok") }
`)
	var output bytes.Buffer
	if _, err := RunJIT(t.Context(), runner, dir, []string{"main.go"}, &output, &output); err != nil || output.String() != "ok\n" {
		t.Fatalf("JIT with fmt: %v\n%s", err, &output)
	}

	if _, err := RunJIT(t.Context(), runner, dir, []string{"./dep"}, &output, &output); err == nil || !strings.Contains(err.Error(), "one main package") {
		t.Fatalf("expected non-main package rejection, got %v", err)
	}
	writeFile(t, mainFile, `package main
import _ "example.com/multibuild/missing"
func main() { println("unexpected") }
`)
	output.Reset()
	if _, err := RunJIT(t.Context(), runner, dir, []string{"."}, &output, &output); err == nil || output.Len() != 0 {
		t.Fatalf("expected unresolved import to fail before execution, got %v and %q", err, &output)
	}
}

func TestJITLibraries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "libgc.dylib")
	writeFile(t, path, "")
	libs, err := jitLibraries(dir, []string{"-lgc", "-L.", "-lresolv", "-lgc"})
	if err != nil || !slices.Equal(libs, []string{path, "libresolv.dylib"}) {
		t.Fatalf("library resolution = %v, %v", libs, err)
	}
	libs, err = jitLibraries(dir, []string{"-O2", "-g", "-framework", "CoreFoundation", "-framework", "Security", "-framework", "Security"})
	if err != nil || !slices.Equal(libs, []string{
		"/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation",
		"/System/Library/Frameworks/Security.framework/Security",
	}) {
		t.Fatalf("framework resolution = %v, %v", libs, err)
	}
	if _, err := jitLibraries(dir, []string{"-framework", "Unknown"}); err == nil {
		t.Fatal("accepted unsupported linker inputs")
	}
}

func TestJITRuntime(t *testing.T) {
	runner := buildJITRunner(t)
	run := func(t *testing.T, dir string) ([]Package, string, error) {
		t.Helper()
		ctx, cancel := stdcontext.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		var output bytes.Buffer
		pkgs, err := RunJIT(ctx, runner, dir, []string{"."}, &output, &output)
		return pkgs, output.String(), err
	}

	t.Run("global roots", func(t *testing.T) {
		dir := writeMultiBuildModule(t, map[string]string{
			"dep/dep.go": `package dep

type Payload [128]uintptr
var held *Payload

func Store() { held = &Payload{0: 41, 127: 42} }
func Check() bool { return held[0] == 41 && held[127] == 42 }
`,
			"main.go": `package main

import (
	"runtime"
	"example.com/multibuild/dep"
)

var held, scratch *dep.Payload

func publish(done chan struct{}) {
	// Exit the producing thread so a stale stack slot cannot keep either
	// payload alive. Their only owners are the two package globals.
	runtime.LockOSThread()
	held = &dep.Payload{0: 17, 127: 18}
	dep.Store()
	close(done)
}

func main() {
	before := runtime.NumGoroutine()
	done := make(chan struct{})
	go publish(done)
	<-done
	for runtime.NumGoroutine() > before { runtime.Gosched() }

	for n := 0; n < 10; n++ {
		runtime.GC()
		for i := 0; i < 8192; i++ {
			scratch = &dep.Payload{0: 99, 127: 100}
		}
	}
	println("main", held[0], held[127], "dep", dep.Check())
}
`,
		})
		for _, warm := range []bool{false, true} {
			pkgs, out, err := run(t, dir)
			if err != nil || out != "main 17 18 dep true\n" {
				t.Fatalf("warm=%v: JIT global roots: %v\n%s", warm, err, out)
			}
			dep := findPkg(pkgs, "example.com/multibuild/dep")
			if dep == nil || dep.ArchiveFile == "" || dep.CacheHit != warm {
				t.Fatalf("expected dependency archive with cache hit = %v", warm)
			}
		}
	})

	t.Run("thread local state and recovery", func(t *testing.T) {
		// Only runtime and standard library packages can declare LLGo TLS.
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "go.mod"), "module "+env.LLGoRuntimePkg+"/_test/jittls\n\ngo 1.27.0\n")
		writeFile(t, filepath.Join(dir, "main.go"), `package main

import "runtime"

//llgointernal:tls
var local int

type operation interface { Apply(int) int }
type add int
func (a add) Apply(n int) int { return int(a) + n }

func worker(op operation, reply chan int) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if local != 0 { panic("shared TLS") }
	local = 9
	defer func() {
		if recover() != "expected" { panic("failed to recover") }
		reply <- op.Apply(local)
	}()
	runtime.GC()
	panic("expected")
}

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	local = 7
	reply := make(chan int)
	offset := 33
	go func() { worker(add(offset), reply) }()
	n := <-reply
	println("main", local, "worker", n)
}
`)
		if _, out, err := run(t, dir); err != nil || out != "main 7 worker 42\n" {
			t.Fatalf("JIT thread state: %v\n%s", err, out)
		}
	})

	t.Run("unrecovered panic", func(t *testing.T) {
		dir := writeMultiBuildModule(t, map[string]string{
			"main.go": `package main
func main() {
	defer println("cleanup")
	panic("jit unhandled")
}
`,
		})
		_, out, err := run(t, dir)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.HasPrefix(out, "cleanup\npanic: jit unhandled\n") {
			t.Fatalf("JIT unrecovered panic: %v\n%s", err, out)
		}
	})
}
