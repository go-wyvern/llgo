// Command llgo-spx compiles a trusted SPX v4 project into a native JIT
// image, a Darwin/arm64 Godot release or a standalone WebAssembly game.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/xgo-dev/llgo/internal/build"
	"github.com/xgo-dev/llgo/internal/env"
)

func main() {
	var web webBuild
	spx := flag.String("spx", "", "SPX v4 module root")
	engine := flag.String("engine", "", "matching gdspxrt executable (also requires <executable>.pck)")
	flag.StringVar(&web.template, "web", "", "unpacked SPX 4.0.4 spx_web directory")
	flag.StringVar(&web.llgo, "llgo", "llgo", "LLGo compiler executable for -web")
	output := flag.String("o", "", "output .llgo file, or new release directory with -engine or -web")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: llgo-spx -spx dir [-engine gdspxrt | -web dir [-llgo path]] -o output project")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 || *spx == "" || *output == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*spx, *engine, *output, flag.Arg(0), web); err != nil {
		fmt.Fprintln(os.Stderr, "llgo-spx:", err)
		os.Exit(1)
	}
}

func run(spx, engine, output, project string, web webBuild) error {
	if engine != "" && web.template != "" {
		return errors.New("-engine and -web are mutually exclusive")
	}
	root := env.LLGoROOT()
	if root == "" {
		return errors.New("set LLGO_ROOT to the LLGo checkout")
	}
	project, err := filepath.Abs(project)
	if err != nil {
		return err
	}
	image := engine == "" && web.template == ""
	if image && filepath.Ext(output) != ".llgo" {
		return errors.New("image output must end in .llgo")
	}
	if engine != "" {
		if err := checkEngine(spx, engine); err != nil {
			return err
		}
	}
	cmd := exec.Command("go", "run", "-mod=readonly", filepath.Join(root, "cmd/llgo-spx/_frontend/main.go"), project)
	cmd.Dir, cmd.Stderr = spx, os.Stderr
	source, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("generate SPX main: %w", err)
	}
	compile := func(path string) error {
		return build.BuildJITImage(spx, "main.go", source, path, true)
	}
	if image {
		return compile(output)
	}
	if err := os.Mkdir(output, 0755); err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			os.RemoveAll(output)
		}
	}()
	if web.template != "" {
		if err := web.build(spx, project, output, source); err != nil {
			return err
		}
		complete = true
		return nil
	}
	lib := filepath.Join(output, "lib")
	if err := os.Mkdir(lib, 0755); err != nil {
		return err
	}
	if err := compile(filepath.Join(lib, "game.llgo")); err != nil {
		return err
	}
	if err := copyProject(spx, project, engine, output); err != nil {
		return err
	}
	bridge := exec.Command("sh", filepath.Join(root, "internal/jit/runner/build.sh"),
		"--spx", filepath.Join(lib, "gdspx-darwin-arm64.dylib"))
	bridge.Stdout, bridge.Stderr = os.Stdout, os.Stderr
	if err := bridge.Run(); err != nil {
		return fmt.Errorf("build Godot extension: %w", err)
	}
	complete = true
	return nil
}

// SPX names installed runtime binaries gdspxrt<version>. Catch a mismatched
// binding before it panics in Godot's interface resolver.
func checkEngine(spx, engine string) error {
	name := filepath.Base(engine)
	if strings.HasPrefix(name, "gdspxrt") && name != "gdspxrt" {
		data, err := os.ReadFile(filepath.Join(spx, "internal/release/runtime.lock.json"))
		if err != nil {
			return err
		}
		var lock struct {
			Version string `json:"runtime_version"`
		}
		if err := json.Unmarshal(data, &lock); err != nil {
			return err
		}
		if name != "gdspxrt"+lock.Version {
			return fmt.Errorf("SPX requires gdspxrt%s, got %s", lock.Version, name)
		}
	}
	for _, path := range []string{engine, engine + ".pck"} {
		if _, err := os.Stat(path); err != nil {
			return err
		}
	}
	return nil
}

func copyProject(spx, project, engine, output string) error {
	if err := os.Mkdir(filepath.Join(output, ".godot"), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(output, ".godot/extension_list.cfg"), []byte("res://gdspx.gdextension\n"), 0644); err != nil {
		return err
	}
	for _, name := range []string{"gdspx.gdextension", "project.godot", "main.tscn"} {
		if err := copyFile(filepath.Join(output, name), filepath.Join(spx, "cmd/spx/template/project", name), 0644); err != nil {
			return err
		}
	}
	if err := copyFile(filepath.Join(output, "gdspxrt"), engine, 0755); err != nil {
		return err
	}
	if err := copyFile(filepath.Join(output, "gdspxrt.pck"), engine+".pck", 0644); err != nil {
		return err
	}
	return walkAssets(project, output, func(name string, dir bool) error {
		dest := filepath.Join(output, name)
		if dir {
			return os.Mkdir(dest, 0755)
		}
		return copyFile(dest, filepath.Join(project, name), 0644)
	})
}

// Use the same project-relative names and source exclusions in native and web releases.
func walkAssets(project, output string, visit func(name string, dir bool) error) error {
	release, err := os.Stat(output)
	if err != nil {
		return err
	}
	assets := os.DirFS(filepath.Join(project, "assets"))
	return fs.WalkDir(assets, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name = path.Join("assets", name)
		if entry.IsDir() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if os.SameFile(info, release) {
				return errors.New("release directory must be outside assets")
			}
			return visit(name, true)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unsupported asset %q", name)
		}
		switch strings.ToLower(filepath.Ext(name)) {
		case ".spx", ".xgo", ".go", ".gox":
			return nil
		}
		return visit(name, false)
	})
}

func copyFile(dst, src string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
