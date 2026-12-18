//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package jsnative_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xgo-dev/llgo/interp"
	"github.com/xgo-dev/llgo/interp/internal/jsnative"
	llssa "github.com/xgo-dev/llgo/ssa"
	"github.com/xgo-dev/llvm"
)

func TestLower(t *testing.T) {
	const api = "github.com/xgo-dev/llgo/interp/testdata/lli/api"
	path := filepath.Join(t.TempDir(), "native.zip")
	cmd := exec.Command("go", "run", "../../../chore/wasmimports", "-native", "-o", path, api, "sync/atomic")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("wasmimports: %v\n%s", err, out)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	imports, err := interp.ReadImports(data)
	if err != nil {
		t.Fatal(err)
	}
	ctx := &interp.Context{Imports: imports}
	checked, err := ctx.CheckPackage("main", map[string][]byte{
		"main.go": []byte(`package main
import "` + api + `"
import "sync/atomic"
type Wrapper struct{ *api.Counter }
var box, promoted any
func main() {
	counter := api.New(40)
	println(counter.Add(2))
	promoted = &Wrapper{counter}
	box = new(atomic.Pointer[api.Counter])
}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := checked.BuildSSA()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jsnative.Lower(pkg, checked.Syntax, nil, nil, nil); err == nil {
		t.Fatal("missing runtime metadata accepted")
	}
	p, err := jsnative.Lower(pkg, checked.Syntax, imports[llssa.PkgRuntime], map[string]bool{"__llgo_module_nocallers": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Prog.Dispose()
	m := p.Module()
	if err := llvm.VerifyModule(m, llvm.ReturnStatusAction); err != nil {
		t.Fatal(err)
	}
	ir := m.String()
	for _, part := range []string{"wasm32-unknown-emscripten", "main.init", "main.main", api + ".New", api + ".(*Counter).Add", "+exception-handling"} {
		if !strings.Contains(ir, part) {
			t.Errorf("missing %q in native IR", part)
		}
	}
	if !strings.Contains(ir, "StartRecoverFrameAlias") {
		t.Fatal("missing host facts must preserve promoted method aliases")
	}
	fast, err := jsnative.Lower(pkg, checked.Syntax, imports[llssa.PkgRuntime], map[string]bool{"__llgo_module_nocallers": true}, map[string]bool{api + ".(*Counter).Add": true})
	if err != nil {
		t.Fatal(err)
	}
	defer fast.Prog.Dispose()
	if strings.Contains(fast.Module().String(), "StartRecoverFrameAlias") {
		t.Fatal("redundant recover alias for promoted method")
	}
	if strings.Contains(ir, "llgo_invoke") {
		t.Error("unexpected interpreter bridge")
	}
}
