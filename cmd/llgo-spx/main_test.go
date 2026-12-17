package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEngineMismatch(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "internal/release/runtime.lock.json")
	if err := os.MkdirAll(filepath.Dir(lock), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, []byte(`{"runtime_version":"4.0.5"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := checkEngine(dir, "gdspxrt4.0.4"); err == nil || !strings.Contains(err.Error(), "requires gdspxrt4.0.5") {
		t.Fatalf("version check: %v", err)
	}
}

// Requires a matching local SPX checkout and engine. No SPX sources or
// binaries are fetched by the test or included in the LLGo module.
func TestSPXRelease(t *testing.T) {
	spx, engine := os.Getenv("LLGO_SPX_ROOT"), os.Getenv("LLGO_SPX_ENGINE")
	if spx == "" || engine == "" {
		t.Skip("set LLGO_SPX_ROOT and LLGO_SPX_ENGINE to run the Godot smoke test")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLGO_ROOT", root)
	project := t.TempDir()
	assets := os.DirFS(filepath.Join(spx, "tutorial/00-Hello/assets"))
	if err := os.CopyFS(filepath.Join(project, "assets"), assets); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{
		"main.spx":          "",
		"assets/hidden.xgo": "",
		"Calf.spx": `onStart => {
	println "LLGO_SPX_STARTED", 6*7
	wait 0.1
	println "LLGO_SPX_FRAME"
	exit 0
}`,
	} {
		if err := os.WriteFile(filepath.Join(project, name), []byte(source), 0644); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	release := filepath.Join(dir, "release")
	if err := run(spx, engine, release, project, webBuild{}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(project); err != nil {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(release, func(path string, entry fs.DirEntry, err error) error {
		switch filepath.Ext(path) {
		case ".go", ".spx", ".xgo", ".gox":
			t.Errorf("shipped source: %s", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Change the absolute paths and start with a fresh HOME and no toolchain.
	moved := filepath.Join(dir, "moved game")
	if err := os.Rename(release, moved); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(moved, "gdspxrt"), "--headless", "--path", ".")
	cmd.Dir = moved
	cmd.Env = []string{"HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "PATH=/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err != nil || bytes.Count(out, []byte("LLGO_SPX_STARTED 42")) != 1 || bytes.Count(out, []byte("LLGO_SPX_FRAME")) != 1 {
		t.Fatalf("run SPX release: %v\n%s", err, out)
	}
}
