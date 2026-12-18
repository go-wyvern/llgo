package build

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

// jitWorkspace adds a temporary script module to a private workspace. Its
// local replacements also cover versions required by the caller's modules.
func jitWorkspace(dir, temp string, packages map[string]map[string][]byte) (string, error) {
	workPath := filepath.Join(temp, "go.work")
	work, err := jitBaseWorkspace(commandEnv{dir: dir}, workPath, packages)
	if err != nil {
		return "", err
	}
	script := new(modfile.File)
	script.AddModuleStmt("llgo.invalid/" + filepath.Base(temp))
	script.AddGoStmt(work.Go.Version)
	work.AddNewUse(temp, "")
	for i, path := range slices.Sorted(maps.Keys(packages)) {
		if err := module.CheckImportPath(path); err != nil {
			return "", err
		}
		_, major, ok := module.SplitPathVersion(path)
		if !ok {
			return "", fmt.Errorf("invalid package module path %q", path)
		}
		files := packages[path]
		if len(files) == 0 {
			return "", fmt.Errorf("JIT package %q has no Go files", path)
		}
		root := filepath.Join(temp, fmt.Sprintf("pkg-%d", i))
		if err := os.Mkdir(root, 0700); err != nil {
			return "", err
		}
		mod := "module " + path + "\n\ngo " + work.Go.Version + "\n"
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(mod), 0600); err != nil {
			return "", err
		}
		for name, source := range files {
			if filepath.Base(name) != name || filepath.Ext(name) != ".go" || module.CheckFilePath(name) != nil {
				return "", fmt.Errorf("invalid filename %q for JIT package %q", name, path)
			}
			if err := os.WriteFile(filepath.Join(root, name), source, 0600); err != nil {
				return "", err
			}
		}
		// A /vN import requires a matching major even for a local replacement.
		version := module.ZeroPseudoVersion(module.PathMajorPrefix(major))
		script.AddRequire(path, version)
		work.AddReplace(path, "", root, "")
	}
	if err := os.WriteFile(filepath.Join(temp, "go.mod"), modfile.Format(script.Syntax), 0600); err != nil {
		return "", err
	}
	return workPath, os.WriteFile(workPath, modfile.Format(work.Syntax), 0600)
}

// Rebase relative paths before moving the workspace. A registered package
// takes precedence over an existing workspace module or replacement.
func jitBaseWorkspace(envCmd commandEnv, dst string, packages map[string]map[string][]byte) (*modfile.WorkFile, error) {
	var env struct{ GOMOD, GOWORK, GOVERSION string }
	cmd := exec.Command("go", "env", "-json", "GOMOD", "GOWORK", "GOVERSION")
	envCmd.configure(cmd)
	data, err := cmd.Output()
	if err != nil {
		return nil, sourceGoConfigError("resolve Go workspace", err)
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, err
	}

	work := &modfile.WorkFile{Syntax: new(modfile.FileSyntax)}
	if src := env.GOWORK; src != "" && src != "off" {
		data, err := os.ReadFile(src)
		if err != nil {
			return nil, err
		}
		work, err = modfile.ParseWork(src, data, nil)
		if err != nil {
			return nil, err
		}
		if sum, err := os.ReadFile(src + ".sum"); err == nil {
			if err := os.WriteFile(dst+".sum", sum, 0600); err != nil {
				return nil, err
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	} else if env.GOMOD != "" && env.GOMOD != os.DevNull {
		work.AddNewUse(filepath.Dir(env.GOMOD), "")
	}
	if work.Go == nil {
		version, _, _ := strings.Cut(env.GOVERSION, " ")
		if err := work.AddGoStmt(strings.TrimPrefix(version, "go")); err != nil {
			return nil, err
		}
	}

	base := filepath.Dir(env.GOWORK)
	for _, use := range work.Use {
		root := resolvePath(base, use.Path)
		data, err := os.ReadFile(filepath.Join(root, "go.mod"))
		if err != nil {
			return nil, err
		}
		if _, registered := packages[modfile.ModulePath(data)]; registered {
			work.DropUse(use.Path)
		} else if root != use.Path {
			work.DropUse(use.Path)
			work.AddNewUse(root, "")
		}
	}
	for _, r := range work.Replace {
		if _, registered := packages[r.Old.Path]; registered {
			work.DropReplace(r.Old.Path, r.Old.Version)
		} else if r.New.Version == "" && !filepath.IsAbs(r.New.Path) {
			// AddReplace with an empty version would discard version-specific replacements.
			r.New.Path = filepath.Join(base, r.New.Path)
			r.Syntax.Token[len(r.Syntax.Token)-1] = modfile.AutoQuote(r.New.Path)
		}
	}
	work.Cleanup()
	return work, nil
}

// A compiler host needs the wasm32 C API for the LLVM archive it embeds.
// Use a private workspace so neither go.mod nor the module cache is edited.
func wasmCompilerWorkspace(commands commandEnv, tmp string) (string, error) {
	const llvm = "github.com/xgo-dev/llvm"
	archive := commands.lookup("LLGO_LLI_ARCHIVE")
	if archive == "" {
		return "", fmt.Errorf("llgo.wasmcompiler requires LLGO_LLI_ARCHIVE")
	}
	bindings := filepath.Join(filepath.Dir(resolvePath(commands.dir, archive)), "llvm-wasm")
	if _, err := os.Stat(filepath.Join(bindings, "go.mod")); err != nil {
		return "", fmt.Errorf("missing LLVM Wasm bindings (rebuild using build-host.sh --with-compiler): %w", err)
	}
	path := filepath.Join(tmp, "go.work")
	work, err := jitBaseWorkspace(commands, path, map[string]map[string][]byte{llvm: nil})
	if err != nil {
		return "", err
	}
	if err = work.AddReplace(llvm, "", bindings, ""); err != nil {
		return "", err
	}
	return path, os.WriteFile(path, modfile.Format(work.Syntax), 0600)
}
