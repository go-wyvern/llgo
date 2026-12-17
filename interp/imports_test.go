//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestLinkImports(t *testing.T) {
	ctx := NewContext()
	for _, pkg := range []HostPackage{
		{Path: "example.org/tool/v4/link", ImportPath: "example.org/tool/v4", Name: "tool", Source: []byte("package tool")},
		{Path: "example.org/tool/v4/link/extras", ImportPath: "example.org/tool/v4/extras", Name: "extras", Source: []byte("package extras")},
		{Path: "other", Name: "other", Source: []byte("package other")},
	} {
		if err := ctx.RegisterPackage(pkg); err != nil {
			t.Fatal(err)
		}
	}
	const src = `package main
//line input.txt:12
import tool "example.org/tool/v4" // example.org/tool/v4
import (
	. ` + "`example.org/tool/v4/extras`" + `
	_ "example.org/tool/v4/shared"
	"other"
)
//line input.txt:17
var name = "example.org/tool/v4"
`
	const want = `package main
//line input.txt:12
import tool "example.org/tool/v4/link" // example.org/tool/v4
import (
	. "example.org/tool/v4/link/extras"
	_ "example.org/tool/v4/shared"
	"other"
)
//line input.txt:17
var name = "example.org/tool/v4"
`
	buf := []byte(src)
	got, err := ctx.hosts.linkImports(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("unexpected imports:\n%s", got)
	}
	if string(buf) != src {
		t.Fatal("modified caller's source")
	}
	if _, err := ctx.hosts.linkImports([]byte("package main; import 42")); err == nil {
		t.Fatal("accepted malformed import")
	}
}

func TestBootstrap(t *testing.T) {
	const src = `package main // entry point
import api "example.org/api"
type T struct{}
func (*T) main() {}
//line game.xgo:10
func main() {
	__llgoBootstrap := api.New()
	__llgoBootstrap.Run()
}
`
	buf := []byte(src)
	got, err := wrapMain(buf, "example.org/runtime")
	if err != nil {
		t.Fatal(err)
	}
	if string(buf) != src {
		t.Fatal("changed caller's source")
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "main.go", got, 0); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`import api "example.org/api"`, "func (*T) main() {}", "//line game.xgo:10", "__llgoBootstrap_.Main(func(){", "__llgoBootstrap.Run()"} {
		if !strings.Contains(string(got), part) {
			t.Fatalf("missing %q in %s", part, got)
		}
	}
	for _, path := range []string{"../app", "unsafe", "C", wirePath} {
		if _, err := wrapMain(buf, path); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	for _, src := range []string{"package main; func (t T) main() {}", "package main; func main() {"} {
		if _, err := wrapMain([]byte(src), "example.org/app"); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
	ctx := NewContext()
	ctx.Bootstrap = "example.org/app"
	if _, err := ctx.CompileIR("main.go", []byte("package main; func main() {}")); err == nil || !strings.Contains(err.Error(), "TargetJSWasm") {
		t.Fatalf("expected native target error, got %v", err)
	}
}
