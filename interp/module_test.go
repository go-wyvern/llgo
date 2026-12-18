//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/xgo-dev/llgo/internal/build"
	"github.com/xgo-dev/llgo/internal/optlevel"
	"github.com/xgo-dev/llgo/interp"
)

func TestDynamicModule(t *testing.T) {
	t.Run("traced", func(t *testing.T) { testDynamicModule(t, false) })
	t.Run("release", func(t *testing.T) { testDynamicModule(t, true) })
}

func testDynamicModule(t *testing.T, release bool) {
	c, root := browserContext(t)
	c.Dir, c.Target = root, interp.TargetJSModule
	src, err := os.ReadFile("testdata/dynamic/side/main.go")
	if err != nil {
		t.Fatal(err)
	}
	image, err := c.CompileIR("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "image.wasm"), image, 0600); err != nil {
		t.Fatal(err)
	}
	conf := build.NewDefaultConf(build.ModeBuild)
	conf.Goos, conf.Goarch, conf.Tags = "js", "wasm", "llgo.dylink"
	conf.PCLNMode, conf.PCLNModeSet = build.PCLNNone, true
	conf.OptLevel = optlevel.O1
	if release {
		conf.Tags += ",llgo.wasm.nocallers,llgo.wasm.fibercache"
		conf.OptLevel = optlevel.O3
	}
	conf.OutFile = filepath.Join(dir, "host.wasm")
	if _, err = build.Build(build.Invocation{Dir: root, Args: []string{"./interp/testdata/dynamic/host"}, Config: conf}); err != nil {
		t.Fatal(err)
	}
	runDynamic(t, dir)
	c.ModuleHost, err = os.ReadFile(conf.OutFile)
	if err != nil {
		t.Fatal(err)
	}
	image, err = c.CompileIR("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"runtime.BoxEface", "runtime.TakePanicReturn", "runtime.PanicOrReturn"} {
		if bytes.Contains(image, []byte(name)) != release {
			t.Fatalf("unexpected %s import for release=%v", name, release)
		}
	}
	if err = os.WriteFile(filepath.Join(dir, "image.wasm"), image, 0600); err != nil {
		t.Fatal(err)
	}
	runDynamic(t, dir)
}
func runDynamic(t *testing.T, dir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-e", `
 const fs = require('fs');
 require('./wasm_exec.js');
 const go = new Go();
 globalThis.image = new Uint8Array(fs.readFileSync("image.wasm"));
 WebAssembly.instantiate(fs.readFileSync("host.wasm"),go.importObject)
 .then(({instance})=>go.run(instance))
 .catch(err=>{ console.error(err); process.exitCode = 1; });
 `)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Equal(bytes.TrimSpace(out), []byte("dynamic ok")) {
		t.Fatalf("run: %v\n%s", err, out)
	}
}

// A single browser host can replay both formats without selecting the
// compiler that originally produced each one. See benchmark/wasm/lli for
// how to build the optional LLVM interpreter archive.
func TestRunMixedImages(t *testing.T) {
	if os.Getenv("LLGO_LLI_ARCHIVE") == "" {
		t.Skip("requires LLGO_LLI_ARCHIVE")
	}
	c, root := browserContext(t)
	dir := t.TempDir()
	hostPath := buildMixedHost(t, root, dir, "")
	host, err := os.ReadFile(hostPath)
	if err != nil {
		t.Fatal(err)
	}
	c.Dir, c.ModuleHost = root, host
	c.Target, c.Mode = interp.TargetJSModule, interp.JIT
	code, err := c.Compile("side.go", []byte(`package main
import "github.com/xgo-dev/llgo/interp/testdata/lli/api"
func main(){api.Send(42)}`))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "side.wasm")
	if err := os.WriteFile(path, code, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../benchmark/wasm/lli/run-host.cjs", dir, "testdata/lli/host.ll", "", path)
	if out, err := cmd.CombinedOutput(); err != nil || !bytes.Contains(out, []byte("mixed ok")) || !bytes.Contains(out, []byte("lli ok")) {
		t.Fatalf("mixed replay: %v\n%s", err, out)
	}
}

func buildMixedHost(t *testing.T, root, dir, extraTags string) string {
	t.Helper()
	conf := build.NewDefaultConf(build.ModeBuild)
	conf.Goos, conf.Goarch = "js", "wasm"
	conf.Tags = "llgo.lli,llgo.dylink,llgo.wasm.nocallers,llgo.wasm.fibercache" + extraTags
	conf.PCLNMode, conf.PCLNModeSet = build.PCLNNone, true
	conf.OptLevel = optlevel.O1
	conf.OutFile = filepath.Join(dir, "host.wasm")
	if _, err := build.Build(build.Invocation{Dir: root, Args: []string{"./interp/testdata/lli"}, Config: conf}); err != nil {
		t.Fatal(err)
	}
	return conf.OutFile
}

func TestStaticWasmCompiler(t *testing.T) {
	archive := os.Getenv("LLGO_LLI_COMPILER_ARCHIVE")
	if archive == "" {
		t.Skip("requires LLGO_LLI_COMPILER_ARCHIVE")
	}
	t.Setenv("LLGO_LLI_ARCHIVE", archive)
	_, root := browserContext(t)
	dir := t.TempDir()
	bundle := filepath.Join(dir, "imports.zip")
	imports := exec.Command("go", "run", "./chore/wasmimports", "-native", "-o", bundle, "github.com/xgo-dev/llgo/interp/testdata/lli/api")
	imports.Dir = root
	if out, err := imports.CombinedOutput(); err != nil {
		t.Fatalf("host imports: %v\n%s", err, out)
	}
	buildMixedHost(t, root, dir, ",llgo.wasmcompiler")
	// Exercise compiler allocations across collections. A small fixture
	// alone can finish before a live C++ pointer held in a Wasm local
	// would have become invisible to the conservative collector.
	ir, err := os.ReadFile("../benchmark/wasm/browser-llvm/testdata/mix.ll")
	if err != nil {
		t.Fatal(err)
	}
	var input bytes.Buffer
	input.Write(ir)
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&input, "\ndefine i32 @step%d(i32 %%x) {\n", i)
		for j := 0; j < 32; j++ {
			fmt.Fprintf(&input, "  call i32 @main.Mix(i32 %%x, i32 %d)\n", j)
		}
		input.WriteString("  ret i32 %x\n}\n")
	}
	file := filepath.Join(dir, "large.ll")
	if err := os.WriteFile(file, input.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../benchmark/wasm/lli/run-host.cjs", dir,
		"testdata/lli/host.ll", bundle, "", file)
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("1564431467\n11355432\ncompiler ok\njit compile ok\njit callbacks ok\nfunction edit ok")) || !bytes.Contains(out, []byte("lli ok")) {
		t.Fatalf("static Wasm compiler: %v\n%s", err, out)
	}
}
