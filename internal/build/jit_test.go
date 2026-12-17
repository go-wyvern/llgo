//go:build darwin && arm64

package build

import (
	"bytes"
	stdcontext "context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestJITPipeline(t *testing.T) {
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
	if _, err := jitLibraries(dir, []string{"-framework", "CoreFoundation"}); err == nil {
		t.Fatal("accepted unsupported linker inputs")
	}
}
