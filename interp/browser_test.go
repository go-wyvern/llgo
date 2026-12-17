//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/xgo-dev/llgo/internal/build"
	"github.com/xgo-dev/llgo/internal/optlevel"
	"github.com/xgo-dev/llgo/interp"
)

// Only the public object name and signatures must match the Wasm host.
type actorSpec struct{}

type autoSpec struct{}
type counterSpec struct{}

func (*autoSpec) Lookup() *counterSpec { panic("called at compile time") }
func (*counterSpec) Move(int) int      { panic("called at compile time") }
func (*counterSpec) OnTick(func())     { panic("called at compile time") }

func browserContext(t *testing.T) (*interp.Context, string) {
	t.Helper()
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
	return c, root
}

// The application and script share an ordinary Go package and its actual
// types, including a private field and a callback that suspends. Replaying
// the image requires neither a second Wasm instance nor the source module.
func TestStandaloneBrowserIR(t *testing.T) {
	c, root := browserContext(t)
	c.Bootstrap = "example.org/app/boot"
	files := map[string]string{
		"go.mod": "module example.org/app\n\ngo 1.25\n",
		"counter/counter.go": `package counter
type Count struct { value int }
type Object struct { Count }
func (c *Count) Add(delta int) { c.value += delta }
func (c *Count) Value() int { return c.value }
var Current Object
`,
		"boot/boot.go": `package boot
import ("example.org/app/counter"; "syscall/js")
func Main(entry func()) {
	counter.Current.Add(40)
	ready := make(chan struct{})
	resume := js.FuncOf(func(js.Value, []js.Value) any { close(ready); return nil })
	defer resume.Release()
	js.Global().Set("resumeApp", resume)
	<-ready
	entry()
	js.Global().Set("total", counter.Current.Value())
}
`,
	}
	for name, body := range files {
		path := filepath.Join(c.Dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ir, err := c.CompileIR("main.go", []byte(`package main
import "example.org/app/counter"
func main() { counter.Current.Add(2) }
`))
	if err != nil {
		t.Fatal(err)
	}
	release := t.TempDir()
	if err := os.WriteFile(filepath.Join(release, "app.llgo"), ir, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-e", `
const fs = require("fs");
globalThis.crypto ??= require("crypto").webcrypto;
delete globalThis.fs;
require(process.argv[1]);
let count = 0;
const instantiate = WebAssembly.instantiate;
WebAssembly.instantiate = (...args) => { count++; return instantiate(...args); };
(async () => {
    const ir = fs.readFileSync("app.llgo");
    for (let i = 1; i <= 2; ++i) {
        delete globalThis.total;
        delete globalThis.resumeApp;
        const {done} = await Go.runIR(ir);
        if (globalThis.total !== undefined || typeof globalThis.resumeApp !== "function")
            throw Error("entry ran before startup");
        globalThis.resumeApp();
        if (await done !== 0 || globalThis.total !== 42 || count !== i || globalThis.__llgoInterpHost !== undefined)
            throw Error("standalone replay failed");
    }
    console.log("single module passed");
})().catch(e => { console.error(e); process.exitCode = 1; });
`, filepath.Join(root, "targets", "wasm_exec.js"))
	cmd.Dir = release
	cmd.Env = append(cmd.Environ(), "PATH=", "LLGO_ROOT=")
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "single module passed") {
		t.Fatalf("standalone replay: %v\n%s", err, out)
	}
}

// Compile both sides with LLGo. Node supplies the WebAssembly engine for CI.
func TestBrowserIR(t *testing.T) {
	c, root := browserContext(t)
	// Only signatures are needed on the build machine.
	if err := c.RegisterPackage(interp.HostPackage{
		Path: "example.org/engine/v4", Name: "engine",
		Source: []byte("package engine; const Offset = 1"),
		Funcs: map[string]any{
			"Mode":   func() string { panic("called at compile time") },
			"Add":    func(int) int { return 0 },
			"Apply":  func(func(int) int) int { return 0 },
			"Check":  func(int64, []byte) error { return nil },
			"Lookup": func(int) *actorSpec { return nil },
			"Choose": func(*actorSpec, func(*actorSpec) *actorSpec) *actorSpec { return nil },
			"Start":  func() {},
		},
		Objects: map[string]interp.HostObject{
			"Actor": {
				Type: reflect.TypeFor[*actorSpec](),
				Methods: map[string]any{
					"Move": func(*actorSpec, int) int { return 0 },
					"On":   func(*actorSpec, func(*actorSpec) int, func()) func() { return nil },
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.LinkPackage(interp.HostPackage{
		Path: "example.org/auto/v2/link", ImportPath: "example.org/auto/v2", Name: "auto",
		Objects: map[string]interp.HostObject{"Counter": {Type: reflect.TypeFor[*counterSpec]()}},
	}, new(autoSpec)); err != nil {
		t.Fatal(err)
	}
	ir, err := c.CompileIR("guest.go", []byte(`package main
import ("fmt"; "os"; "time"; "example.org/engine/v4"; "example.org/auto/v2")
var state int
func main(){
    switch mode := engine.Mode(); mode {
    case "linked":
        var p *auto.Counter = auto.Lookup()
        if p != auto.Lookup() || p.Move(1) != 1 { panic("linked object") }
        off := p.OnTick(func(){ panic("revoked handler ran") })
        off()
        off()
        // The first live handler must suspend without blocking the second.
        wake := make(chan struct{})
        done := make(chan int)
        p.OnTick(func(){ <-wake; done <- p.Move(2) })
        p.OnTick(func(){ close(wake) })
        engine.Start()
        if <-done != 3 { panic("linked event") }
        return
    case "events", "eventpanic", "eventlastpanic", "eventexit", "eventhostpanic", "eventcancel":
        a := engine.Lookup(1)
        if a == nil || engine.Lookup(1) != a || engine.Lookup(0) != nil { panic("object identity") }
        if engine.Choose(nil, func(p *engine.Actor) *engine.Actor {
            if p != nil { panic("expected nil") }
            return a
        }) != a { panic("callback result") }
        off := a.On(func(*engine.Actor) int { return 99 }, func(){})
        off()
        off()
        done := make(chan struct{})
        count := 0
        a.On(func(p *engine.Actor) int {
            if p != a { panic("callback identity") }
            switch mode {
            case "eventpanic": panic("event failure")
            case "eventlastpanic": defer close(done); panic("event failure")
            case "eventexit": os.Exit(7)
            case "eventhostpanic": return p.Move(-1)
            }
            count++
            return p.Move(count)
        }, func(){ close(done) })
        engine.Start()
        <-done
        if mode == "events" && count != 2 { panic("event count") }
        return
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
	replayBrowser(t, root, ir, "./interp/testdata/webhost")
}

func replayBrowser(t *testing.T, root string, ir []byte, hostPath string) {
	t.Helper()
	release := t.TempDir()
	if err := os.WriteFile(filepath.Join(release, "game.llgo"), ir, 0600); err != nil {
		t.Fatal(err)
	}

	conf := build.NewDefaultConf(build.ModeBuild)
	conf.Goos, conf.Goarch = "js", "wasm"
	conf.OptLevel = optlevel.O1
	conf.PCLNMode, conf.PCLNModeSet = build.PCLNNone, true
	conf.OutFile = filepath.Join(release, "host.wasm")
	if _, err := build.Build(build.Invocation{Dir: root, Args: []string{hostPath}, Config: conf}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-e", `
const files = require("fs");
delete globalThis.fs;
require("./wasm_exec.js");
globalThis.gameIR = new Uint8Array(files.readFileSync("game.llgo"));
// Browser main threads reject synchronous construction for large guests.
// Enforce that restriction for all guest sizes, including the small CI image.
WebAssembly.Instance = new Proxy(WebAssembly.Instance, {
  construct() { throw new Error("synchronous WebAssembly.Instance"); }
});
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
