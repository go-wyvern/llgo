package build

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildJSImage(t *testing.T) {
	if testing.Short() {
		t.Skip("links and runs a GoJS program")
	}
	for _, tool := range []string{"emcc", "node"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("requires %s", tool)
		}
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLGO_ROOT", root)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	dir := t.TempDir()
	const mod = "module example.org/app\n\ngo 1.25\n"
	writeFile(t, filepath.Join(dir, "go.mod"), mod)
	const invalid = `package main; func main() { missingFunction() }`
	if wasm, factory, err := BuildJSImage(dir, "bad.go", []byte(invalid), JSImageOptions{}); err == nil ||
		!strings.Contains(err.Error(), "missingFunction") || wasm != nil || factory != nil {
		t.Fatalf("expected compiler diagnostic with no image: %v", err)
	}
	const source = `package main; import "host"; func main() { println(host.Answer()) }`
	packages := map[string]map[string][]byte{
		"host": {"host_js.go": []byte("//go:build llgo.interp && wasm\n\npackage host; func Answer() int { return 42 }")},
	}
	wasm, factory, err := BuildJSImage(dir, "demo.go", []byte(source), JSImageOptions{Packages: packages})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(wasm, []byte("\x00asm")) || !bytes.Contains(factory, []byte("LLGoModule")) ||
		bytes.Contains(factory, []byte(goJSWasmMarkerPrefix)) || bytes.Contains(factory, []byte("globalThis.LLGoModule = factory")) {
		t.Fatal("expected Wasm and a bare LLGoModule factory")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("changed script directory: %v, %v", entries, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "go.mod")); err != nil || string(got) != mod {
		t.Fatalf("changed script module: %q, %v", got, err)
	}
	stage := t.TempDir()
	writeFile(t, filepath.Join(stage, "main.wasm"), string(wasm))
	writeFile(t, filepath.Join(stage, "factory.cjs"), string(factory))
	const run = `
const factory = require("./factory.cjs");
const binary = new WebAssembly.Module(require("fs").readFileSync("main.wasm"));
factory({
  noInitialRun: true,
  noExitRuntime: false,
  instantiateWasm(imports, receive) {
    receive(new WebAssembly.Instance(binary, imports));
  },
}).then(m => m.callMain([]));
`
	cmd := exec.CommandContext(t.Context(), "node", "-e", run)
	cmd.Dir = stage
	if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "42" {
		t.Fatalf("run image: %v\n%s", err, out)
	}
}

func TestBuildJSImageRejectsInvalidFilename(t *testing.T) {
	if wasm, factory, err := BuildJSImage(t.TempDir(), "../outside.go", nil, JSImageOptions{}); err == nil || wasm != nil || factory != nil {
		t.Fatalf("invalid filename: %v", err)
	}
}
