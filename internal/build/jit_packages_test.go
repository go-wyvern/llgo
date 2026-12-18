package build

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestJITWorkspace(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLGO_ROOT", root)
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOFLAGS", " ")
	t.Setenv("GOWORK", "off")

	for _, tc := range []string{"no module", "module", "workspace", "workspace use"} {
		t.Run(tc, func(t *testing.T) {
			dir, stage := t.TempDir(), t.TempDir()
			files := map[string]string{}
			host := "package host; const number = 40"
			if tc != "no module" {
				files["go.mod"] = "module example.org/app\ngo 1.25\nrequire example.org/tool/v4 v4.2.0\nrequire example.org/local v1.0.0\n"
				files["app/app.go"] = "package app; const A = 20"
				files["local lib/go.mod"] = "module example.org/local\ngo 1.25\n"
				files["local lib/local.go"] = "package local; const B = 20"
				host = `package host; import ("example.org/app/app"; "example.org/local"); const number = app.A + local.B`
				if tc == "module" {
					files["go.mod"] += "replace example.org/local => \"./local lib\"\n"
				} else {
					files["go.work"] = "go 1.25\nuse .\nreplace example.org/local => \"./local lib\"\n"
					if tc == "workspace use" {
						files["go.work"] += "use ./old\n"
						files["old/go.mod"] = "module example.org/tool/v4\ngo 1.25\n"
						t.Setenv("GOWORK", "")
					} else {
						files["go.work"] += "replace example.org/tool/v4 => ./missing\n"
						t.Setenv("GOWORK", filepath.Join(dir, "go.work"))
					}
				}
			}
			for name, data := range files {
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				writeFile(t, path, data)
			}
			pkgs := map[string]map[string][]byte{
				"host": {
					"number.go": []byte(host),
					"host.go":   []byte(`package host; import "example.org/tool/v4"; const Answer = number + tool.Value`),
				},
				"example.org/tool/v4": {"tool.go": []byte("package tool; const Value = 2")},
			}
			src := `package main; import "host"; func main() { println(host.Answer) }`
			initial := os.Getenv("GOWORK")
			work, err := jitWorkspace(dir, stage, pkgs)
			if err != nil {
				t.Fatal(err)
			}
			name := filepath.Join(stage, "main.go")
			writeFile(t, name, src)
			cmd := exec.CommandContext(t.Context(), "go", "list", "-mod=readonly", "-export", name)
			cmd.Dir = dir
			cmd.Env = withEnv(os.Environ(), "GOWORK="+work)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("load registered packages: %v\n%s", err, out)
			}
			if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && !testing.Short() {
				var out bytes.Buffer
				if err := BuildJITImage(dir, "main.go", []byte(src), &out, JITImageOptions{Packages: pkgs}); err != nil {
					t.Fatal(err)
				}
				if !bytes.HasPrefix(out.Bytes(), []byte("LLGOIR01")) {
					t.Fatal("missing executable image")
				}
			}
			if os.Getenv("GOWORK") != initial {
				t.Fatal("changed process workspace")
			}
			for name, want := range files {
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || string(data) != want {
					t.Fatalf("changed %s: %q, %v", name, data, err)
				}
			}
			for _, name := range []string{"go.sum", "go.work.sum", "host", "main.go"} {
				if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
					t.Fatalf("unexpected %s: %v", name, err)
				}
			}
		})
	}
}

func TestJITWorkspaceRejectsInvalidPackages(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	for path, files := range map[string]map[string][]byte{
		"../bad":   {"x.go": nil},
		"empty":    nil,
		"escape":   {"../outside.go": nil},
		"absolute": {"/outside.go": nil},
		"windows":  {`..\outside.go`: nil},
		"bad":      {"bad.txt": nil},
	} {
		if _, err := jitWorkspace(t.TempDir(), t.TempDir(), map[string]map[string][]byte{path: files}); err == nil {
			t.Errorf("accepted %q: %v", path, files)
		}
	}
}

func TestWasmCompilerWorkspace(t *testing.T) {
	dir := t.TempDir()
	temp := t.TempDir()
	archive := filepath.Join(dir, "sdk", "liblli-compiler.a")
	cmd := commandEnv{dir: dir, environ: withEnv(os.Environ(), "GOWORK="+filepath.Join(dir, "go.work"), "LLGO_LLI_ARCHIVE="+archive)}
	if _, err := wasmCompilerWorkspace(cmd, temp); err == nil {
		t.Fatal("missing LLVM bindings accepted")
	}
	const original = "go 1.25\nuse .\nreplace github.com/xgo-dev/llvm => ./native\nreplace example.org/guest => ./guest\n"
	for name, text := range map[string]string{
		"go.work": original, "go.mod": "module example.org/host\ngo 1.25\n",
		"sdk/llvm-wasm/go.mod": "module github.com/xgo-dev/llvm\ngo 1.25\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	path, err := wasmCompilerWorkspace(cmd, temp)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"sdk/llvm-wasm", "guest"} {
		if !bytes.Contains(data, []byte(filepath.Join(dir, rel))) {
			t.Errorf("missing %s in %s", rel, data)
		}
	}
	if bytes.Contains(data, []byte("./native")) {
		t.Errorf("native replacement survived: %s", data)
	}
	if data, err = os.ReadFile(filepath.Join(dir, "go.work")); err != nil || string(data) != original {
		t.Fatalf("host workspace changed: %s, %v", data, err)
	}
}
