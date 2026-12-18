package main

import (
	"go/types"
	"os"
	"path/filepath"
	"testing"

	"github.com/xgo-dev/llgo/internal/wasmmeta"
	"github.com/xgo-dev/llgo/interp"
)

func TestNativeArchive(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LLGO_LLI_ARCHIVE", filepath.Join(dir, "host.a"))
	prev := *handles
	*handles = true
	defer func() { *handles = prev }()
	if nativeLayout() {
		t.Fatal("interpreter-only archives should use opaque metadata")
	}
	if err := os.Mkdir(filepath.Join(dir, "llvm-wasm"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "llvm-wasm", "go.mod"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	// The interpreter and compiler archives often share a build directory.
	t.Setenv("LLGO_LLI_ARCHIVE", filepath.Join(dir, "liblli.a"))
	if nativeLayout() {
		t.Fatal("a sibling compiler changed the interpreter metadata")
	}
	t.Setenv("LLGO_LLI_ARCHIVE", filepath.Join(dir, "liblli-compiler.a"))
	const api = "github.com/xgo-dev/llgo/interp/testdata/lli/api"
	path := filepath.Join(dir, "native.zip")
	if err := run(path, "", "", []string{api, "sync"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := interp.ReadImports(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Import(wasmmeta.RuntimePath); err == nil {
		t.Fatal("compiler runtime should not be available to scripts")
	}
	rt := roots[wasmmeta.RuntimePath]
	if rt == nil {
		t.Fatal("missing runtime metadata")
	}
	if _, ok := rt.Scope().Lookup("ptrtype").(*types.TypeName); !ok {
		t.Fatal("missing runtime type alias")
	}
	if _, ok := rt.Scope().Lookup("arrayequal").(*types.Func); !ok {
		t.Fatal("missing private runtime function")
	}
	counter := roots[api].Scope().Lookup("Counter").Type().Underlying().(*types.Struct)
	if !types.Identical(counter.Field(0).Type(), types.Typ[types.Int]) {
		t.Fatal("lost private field layout")
	}
	m := roots["sync"].Scope().Lookup("Map").Type().Underlying().(*types.Struct)
	trie := m.Field(m.NumFields() - 1).Type().Underlying().(*types.Struct)
	if trie.Field(trie.NumFields()-1).Name() != "entries" {
		t.Fatal("missing LLGo sync.Map layout")
	}
}
