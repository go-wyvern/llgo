package main

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Verify the browser's actual transitive imports when an SPX checkout is
// available. The XGo frontend itself still uses ixgo at build time.
func TestWebModule(t *testing.T) {
	spx := os.Getenv("LLGO_SPX_ROOT")
	if spx == "" {
		t.Skip("set LLGO_SPX_ROOT to check the SPX web dependency graph")
	}
	frontend, err := filepath.Abs("_frontend/main.go")
	if err != nil {
		t.Fatal(err)
	}
	generate := exec.Command("go", "run", "-mod=readonly", frontend, "tutorial/02-Dragon")
	generate.Dir, generate.Stderr = spx, os.Stderr
	source, err := generate.Output()
	if err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	if err := stageWebModule(spx, stage, source); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(filepath.Join(stage, "internal/core/scratch/llgo_web_list_test.go"), "_web/scratch/list_test.go", 0644); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(filepath.Join(stage, "pkg/ispx/compiled_test.go"), "_web/ispx_test.go", 0644); err != nil {
		t.Fatal(err)
	}
	check := exec.Command("go", "test", "-mod=readonly", "-run", "^TestCompiled(ListQueries|Restart)$", "./internal/core/scratch", "./pkg/ispx")
	check.Dir = stage
	check.Env = append(check.Environ(), "GOWORK=off")
	if log, err := check.CombinedOutput(); err != nil {
		t.Fatalf("compiled SPX runtime tests: %v\n%s", err, log)
	}
	list := exec.Command("go", "list", "-mod=readonly", "-deps", "./pkg/ispx/compiled")
	list.Dir = stage
	list.Env = append(list.Environ(), "GOOS=js", "GOARCH=wasm", "GOWORK=off")
	deps, err := list.CombinedOutput()
	if err != nil {
		t.Fatalf("list browser dependencies: %v\n%s", err, deps)
	}
	for _, pkg := range strings.Fields(string(deps)) {
		if strings.HasPrefix(pkg, "github.com/goplus/ixgo") {
			t.Errorf("unexpected browser dependency: %s", pkg)
		}
	}
}

func TestRenameGameMain(t *testing.T) {
	source := []byte("package main\nconst example = \"func main() {}\"\n//line main.spx:50:1\nfunc main() {}\n")
	game, err := renameGameMain(source)
	if err != nil || !bytes.Equal(game, bytes.Replace(source, []byte("\nfunc main"), []byte("\nfunc gameMain"), 1)) {
		t.Fatalf("entry point: %s, %v", game, err)
	}
	if _, err := renameGameMain([]byte("package main\nfunc (Game) main() {}")); err == nil {
		t.Fatal("accepted a method instead of a main function")
	}
}

func TestWebRelease(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell compiler stubs")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLGO_ROOT", root)
	dir := t.TempDir()
	t.Chdir(dir)
	write := func(name, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(data), 0755); err != nil {
			t.Fatal(err)
		}
	}
	// Exercise both tool invocations without downloading or building SPX.
	write("go", `#!/bin/sh
set -eu
test "$1" = run
test "$2" = -mod=readonly
test -f "$3"
test -f "$4/main.spx"
printf 'package main\nfunc main() {}\n'
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	write("llgo", `#!/bin/sh
set -eu
test "$GOOS/$GOARCH" = js/wasm
test "$1" = build
test "$2" = -tags=llgo.wasm.fibercache
shift
test "$2" = -O3
test "$3" = -pclntab=none
shift 2
test "$2" = -o
test -f go.mod
test -f pkg/ispx/internal/memfs/memfs.go
grep -q 'func RegisterCompiled(' pkg/ispx/ispx.go
for file in bridge_js.go input_session.go filesystem.go; do
	grep -q '^package ispx' "pkg/ispx/$file"
done
grep -q '^func gameMain()' "$4/game.go"
grep -q 'ispx.RegisterCompiled(gameMain)' "$4/main.go"
if [ "$TEST_LLGO" = fail ]; then exit 1; fi
printf 'compiled' > "$3"
if [ "$TEST_LLGO" = success ]; then printf 'loader' > "$(dirname "$3")/wasm_exec.js"; fi
`)
	write("spx/go.mod", "module github.com/goplus/spx/v4\n")
	for _, name := range []string{"fs", "internal/core/scratch", "pkg/spx", "pkg/scratchcompat", "pkg/ispx/internal/memfs"} {
		write("spx/"+name+"/memfs.go", "package example")
	}
	for _, name := range []string{"bridge_js.go", "filesystem.go", "input_session.go", "ispx.go"} {
		write("spx/pkg/ispx/"+name, "package ispx\n")
	}
	for _, name := range []string{
		"index.html", "runner.html", "lab/index.js", "lab/index.css", "game.js", "fflate.js",
		"input-session.js", "capture.js", "worker.message.manager.js", "engine.js", "engine.zip",
		"engine.wasm", "engine.audio.position.worklet.js", "engine.audio.worklet.js",
		"ispx.wasm", "go.wasm.exec.js", "game.zip", "game-30.zip", "ispx.wasm.br", "engine.wasm.br", "wasm_exec.js",
	} {
		write("template/"+name, "old")
	}
	write("template/engine.worker.js", "")
	write("game/main.spx", "source")
	write("game/builder-meta.json", "{}")
	write("game/assets/index.json", "{}")
	write("game/assets/img/icon.png", "img")
	write("game/assets/img/hidden.SPX", "source")
	write("game/assets/hidden.xgo", "source")

	web := webBuild{template: "template", llgo: "./llgo"}
	build := func(output string) error { return run("spx", "", output, "game", web) }
	t.Setenv("TEST_LLGO", "success")
	if err := run("spx", "gdspxrt", "new", "game", web); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("web with native engine: %v", err)
	}
	if err := build("template"); !os.IsExist(err) {
		t.Fatalf("output equals template: %v", err)
	}
	if err := os.Symlink("template/lab", "alias"); err != nil {
		t.Fatal(err)
	}
	if err := build("alias/nested"); err == nil || !strings.Contains(err.Error(), "outside the web template") {
		t.Fatalf("output inside template: %v", err)
	}
	if err := build("site"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"template/ispx.wasm": "old", "spx/pkg/ispx/bridge_js.go": "package ispx\n",
		"site/ispx.wasm": "compiled", "site/go.wasm.exec.js": "loader", "site/engine.worker.js": "",
	} {
		if got, err := os.ReadFile(name); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"template/lab/nested", "spx/pkg/ispx/compiled", "site/ispx.wasm.br", "site/engine.wasm.br", "site/game-30.zip", "site/wasm_exec.js"} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Errorf("unexpected %s: %v", name, err)
		}
	}
	game, err := zip.OpenReader("site/game.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer game.Close()
	if len(game.File) != 3 {
		t.Fatalf("expected only game resources, got %d files", len(game.File))
	}
	for _, name := range []string{"builder-meta.json", "assets/index.json", "assets/img/icon.png"} {
		if _, err := fs.ReadFile(&game.Reader, name); err != nil {
			t.Error(err)
		}
	}
	for _, mode := range []string{"fail", "missing-loader"} {
		t.Setenv("TEST_LLGO", mode)
		if err := build("partial"); err == nil {
			t.Errorf("unexpected success in %s", mode)
		}
		if _, err := os.Stat("partial"); !os.IsNotExist(err) {
			t.Errorf("partial release left behind in %s", mode)
		}
	}
}
