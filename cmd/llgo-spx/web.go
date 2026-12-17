// Support for the SPX 4.0.4 web bridge and runtime.
package main

import (
	"archive/zip"
	_ "embed"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type webBuild struct {
	template string
	llgo     string
}

func (w webBuild) build(spx, project, output string, source []byte) error {
	if err := copyWebTemplate(w.template, output); err != nil {
		return fmt.Errorf("copy SPX web template: %w", err)
	}
	if err := packWebProject(project, output); err != nil {
		return fmt.Errorf("pack game.zip: %w", err)
	}
	stage, err := os.MkdirTemp("", "llgo-spx-web-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := stageWebModule(spx, stage, source); err != nil {
		return fmt.Errorf("prepare SPX web module: %w", err)
	}
	// Resolve relative compiler paths before changing the working directory.
	compiler, err := exec.LookPath(w.llgo)
	if err != nil {
		return err
	}
	compiler, err = filepath.Abs(compiler)
	if err != nil {
		return err
	}
	cmd := exec.Command(compiler, "build", "-tags=llgo.wasm.fibercache", "-O3", "-pclntab=none", "-o", filepath.Join(stage, "ispx.wasm"), "./pkg/ispx/compiled")
	cmd.Dir = stage
	cmd.Env = append(cmd.Environ(), "GOOS=js", "GOARCH=wasm", "GOWORK=off")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("compile SPX WebAssembly: %w", err)
	}
	// LLGo emits a loader containing the factory for this particular module.
	// The standard Go loader in the template cannot instantiate that pair.
	if err := copyFile(filepath.Join(output, "go.wasm.exec.js"), filepath.Join(stage, "wasm_exec.js"), 0644); err != nil {
		return err
	}
	return copyFile(filepath.Join(output, "ispx.wasm"), filepath.Join(stage, "ispx.wasm"), 0644)
}

// Keep the SPX module path and its internal package boundaries. Only the
// bridge, resource and input helpers are reused from the ispx package.
// The interpreter and the build-time XGo frontend stay out of the browser.
func stageWebModule(spx, stage string, source []byte) error {
	files, err := os.ReadDir(spx)
	if err != nil {
		return err
	}
	for _, file := range files {
		name := file.Name()
		if name == "go.mod" || name == "go.sum" || (strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")) {
			if err := copyFile(filepath.Join(stage, name), filepath.Join(spx, name), 0644); err != nil {
				return err
			}
		}
	}
	for _, dir := range []string{"fs", "internal", "pkg/spx", "pkg/scratchcompat", "pkg/ispx/internal/memfs"} {
		if err := os.CopyFS(filepath.Join(stage, dir), os.DirFS(filepath.Join(spx, dir))); err != nil {
			return err
		}
	}
	main := filepath.Join(stage, "pkg/ispx/compiled")
	if err := os.Mkdir(main, 0755); err != nil {
		return err
	}
	bridge := filepath.Dir(main)
	for _, name := range []string{"bridge_js.go", "filesystem.go", "input_session.go"} {
		if err := copyFile(filepath.Join(bridge, name), filepath.Join(spx, "pkg/ispx", name), 0644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(bridge, "ispx.go"), webRuntime, 0644); err != nil {
		return err
	}
	source, err = optimizeWebSource(source)
	if err != nil {
		return err
	}
	source, err = optimizeWebLists(source)
	if err != nil {
		return err
	}
	scratch := filepath.Join(stage, "internal/core/scratch")
	if err := os.WriteFile(filepath.Join(scratch, "llgo_web_list.go"), webList, 0644); err != nil {
		return err
	}
	game, err := renameGameMain(source)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(main, "game.go"), game, 0644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(main, "main.go"), []byte(webMain), 0644)
}

// Rename the entry point without touching source text in comments or literals,
// or losing the frontend's original //line mappings.
func renameGameMain(source []byte) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "game.go", source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == "main" {
			start := fset.PositionFor(fn.Name.Pos(), false).Offset
			return append(append(source[:start:start], "gameMain"...), source[start+len("main"):]...), nil
		}
	}
	return nil, errors.New("generated SPX source has no main function")
}

// Enumerate runtime files instead of copying an old project, compressed
// siblings, or the original interpreter and its loader from the template.
func copyWebTemplate(template, output string) error {
	// The fresh output directory must not change the unpacked template, even
	// if its parent was supplied through a symlink.
	root, err := os.Stat(template)
	if err != nil {
		return err
	}
	parent, err := filepath.Abs(filepath.Dir(output))
	if err != nil {
		return err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	for ; ; parent = filepath.Dir(parent) {
		info, err := os.Stat(parent)
		if err != nil {
			return err
		}
		if os.SameFile(info, root) {
			return errors.New("release directory must be outside the web template")
		}
		if parent == filepath.Dir(parent) {
			break
		}
	}
	if err := os.Mkdir(filepath.Join(output, "lab"), 0755); err != nil {
		return err
	}
	for _, name := range []string{
		"index.html", "runner.html", "lab/index.js", "lab/index.css", "game.js", "fflate.js",
		"input-session.js", "capture.js", "worker.message.manager.js", "engine.js", "engine.zip",
		"engine.wasm", "engine.worker.js", "engine.audio.position.worklet.js", "engine.audio.worklet.js",
	} {
		if err := copyFile(filepath.Join(output, name), filepath.Join(template, name), 0644); err != nil {
			return err
		}
	}
	for _, name := range []string{"engine.icon.png", "engine.apple-touch-icon.png", "engine.png", "meter.css", "meter.js"} {
		err := copyFile(filepath.Join(output, name), filepath.Join(template, name), 0644)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func packWebProject(project, output string) error {
	if _, err := os.Stat(filepath.Join(project, "assets/index.json")); err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Join(output, "game.zip"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	defer out.Close()
	archive := zip.NewWriter(out)
	add := func(name string, dir bool) error {
		if dir {
			return nil
		}
		in, err := os.Open(filepath.Join(project, name))
		if err != nil {
			return err
		}
		defer in.Close()
		dst, err := archive.Create(name)
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, in)
		return err
	}
	if err := walkAssets(project, output, add); err != nil {
		return err
	}
	// The web lab reads this optional project metadata for input captures.
	meta := "builder-meta.json"
	if info, err := os.Lstat(filepath.Join(project, meta)); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported asset %q", meta)
		}
		if err := add(meta, false); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return archive.Close()
}

//go:embed _web/scratch/list.go
var webList []byte

//go:embed _web/ispx.go
var webRuntime []byte

const webMain = `package main

import (
	"syscall/js"

	"github.com/goplus/spx/v4/pkg/ispx"
)

func main() {
	ispx.RegisterCompiled(gameMain)
	js.Global().Get("console").Call("log", "SPX compiled game ready")
	select {}
}
`
