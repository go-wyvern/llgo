//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xgo-dev/llgo/internal/build"
	"github.com/xgo-dev/llgo/internal/optlevel"
	"github.com/xgo-dev/llgo/interp"
)

// Compile both sides with LLGo. Node supplies the WebAssembly engine for CI.
func TestBrowserIR(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a Wasm host and guest")
	}
	for _, name := range []string{"node", "emcc"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("requires %s", name)
		}
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LLGO_ROOT", root)
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	c := interp.NewContext()
	c.Dir, c.Target = t.TempDir(), interp.TargetJSWasm
	// Only signatures are needed on the build machine.
	if err := c.RegisterPackage(interp.HostPackage{
		Path: "example.org/engine/v4", Name: "engine",
		Source: []byte("package engine; const Offset = 1"),
		Funcs: map[string]any{
			"Mode":  func() string { panic("called at compile time") },
			"Add":   func(int) int { return 0 },
			"Apply": func(func(int) int) int { return 0 },
			"Check": func(int64, []byte) error { return nil },
		},
	}); err != nil {
		t.Fatal(err)
	}
	ir, err := c.CompileIR("guest.go", []byte(`package main
import ("fmt"; "os"; "time"; "example.org/engine/v4")
var state int
func main(){
    switch engine.Mode() {
    case "exit": os.Exit(2)
    case "panic": panic("guest panic")
    case "cancel": time.Sleep(10*time.Second); panic("resumed after cancellation")
    }
    time.Sleep(time.Millisecond)
    state+=engine.Offset
    n:=engine.Apply(func(i int)int{return engine.Add(i+state)})
    err:=engine.Check(9007199254740993,[]byte{0,255})
    fmt.Println(os.Args[0],n,err.Error())
    os.Exit(-9007199254740993)
}`))
	if err != nil {
		t.Fatal(err)
	}
	release := t.TempDir()
	if err := os.WriteFile(filepath.Join(release, "game.llgo"), ir, 0600); err != nil {
		t.Fatal(err)
	}

	conf := build.NewDefaultConf(build.ModeBuild)
	conf.Goos, conf.Goarch = "js", "wasm"
	conf.OptLevel = optlevel.O1
	conf.PCLNMode, conf.PCLNModeSet = build.PCLNNone, true
	conf.OutFile = filepath.Join(release, "host.wasm")
	if _, err := build.Build(build.Invocation{Dir: root, Args: []string{"./interp/testdata/webhost"}, Config: conf}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-e", `
const files = require("fs");
delete globalThis.fs;
require("./wasm_exec.js");
globalThis.gameIR = new Uint8Array(files.readFileSync("game.llgo"));
const go = new Go();
WebAssembly.instantiate(files.readFileSync("host.wasm"),go.importObject)
  .then(({instance}) => go.run(instance))
  .then(() => {
    if (globalThis.result !== "success" || globalThis.__llgoInterpHost !== undefined)
        throw new Error("browser image replay failed");
    console.log("replay passed");
  }).catch(err => {console.error(err);process.exitCode = 1;});
`)
	cmd.Dir = release
	cmd.Env = append(cmd.Environ(), "PATH=", "LLGO_ROOT=")
	if output, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(output), "replay passed") {
		t.Fatalf("browser replay: %v\n%s", err, output)
	}
}
