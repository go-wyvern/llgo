//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp_test

import (
	"reflect"
	"testing"

	"github.com/xgo-dev/llgo/interp"
)

type keySpec int64
type moverSpec interface{ Move(int) int }

func TestBrowserFrames(t *testing.T) {
	c, root := browserContext(t)
	if err := c.RegisterPackage(interp.HostPackage{
		Path: "example.org/engine/v4", Name: "engine",
		Types: map[string]reflect.Type{"Key": reflect.TypeFor[keySpec](), "Mover": reflect.TypeFor[moverSpec]()},
		Funcs: map[string]any{
			"Echo":          func(moverSpec, ...any) (moverSpec, []any) { return nil, nil },
			"Now":           interp.Await(func(keySpec, func(keySpec, string)) func() { return nil }),
			"Mode":          func() string { return "" },
			"Current":       func() *actorSpec { return nil },
			"WaitNextFrame": interp.Await(func(func(float64)) func() { return nil }),
		},
		Objects: map[string]interp.HostObject{
			"Actor": {
				Type: reflect.TypeFor[*actorSpec](),
				Methods: map[string]any{
					"Move":   func(*actorSpec, int) int { return 0 },
					"OnKeys": interp.Async(func(*actorSpec, func() bool, func(keySpec, []keySpec, moverSpec, any)) func() { return nil }),
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	ir, err := c.CompileIR("frames.go", []byte(`package main
import "example.org/engine/v4"

func main() {
    a := engine.Current()
    v, args := engine.Echo(a, engine.Key(42), nil, "msg", []engine.Key{7,8}, a, (*engine.Actor)(nil), []byte{0,255})
    if v != a || v.Move(0) != 0 || len(args) != 7 || args[0] != engine.Key(42) ||
        args[1] != nil || args[2] != "msg" || args[3].([]engine.Key)[1] != 8 ||
        args[4] != a || args[5] != (*engine.Actor)(nil) || args[6].([]byte)[1] != 255 { panic("echo") }
    if k, s := engine.Now(6); k != 7 || s != "now" { panic("inline completion") }
    done := make(chan struct{})
    started := false
    mode := engine.Mode()
    a.OnKeys(func() bool {
        if mode == "sync" { engine.WaitNextFrame() }
        return !started
    }, func(k engine.Key, keys []engine.Key, source engine.Mover, message any) {
        started = true
        if k != 9007199254740993 || len(keys) != 2 || keys[0] != k { panic("keys") }
        if source != a { panic("event source") }
        n := source.Move(1)
        dt := engine.WaitNextFrame()
        if message != k { panic("lost event payload") }
        if mode == "panic" { panic("after frame") }
        if mode == "parallel" {
            if dt != float64(n)/4 { panic("crossed continuations") }
            if a.Move(1) == 4 { close(done) }
            return
        }
        if dt != 0.25 || a.Move(n) != 2 { panic("first frame") }
        dt += engine.WaitNextFrame()
        if dt != 0.75 || keys[1] != 3 || a.Move(int(keys[1])) != 5 { panic("second frame") }
        close(done)
    })
    <-done
}`))
	if err != nil {
		t.Fatal(err)
	}
	replayBrowser(t, root, ir, "./interp/testdata/frames")
}
