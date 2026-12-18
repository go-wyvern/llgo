package main

import (
	"archive/zip"
	"bytes"
	"go/types"
	"os"
	"path/filepath"
	"testing"

	"github.com/xgo-dev/llgo/interp"
)

func TestHandleMetadata(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("LLGO_LLI_ARCHIVE", "")
	dir := t.TempDir()
	for name, src := range map[string]string{
		"go.mod": "module example.org/host\n\ngo 1.23\n",
		"host.go": `package host
type Leaf struct { n int }
func (*Leaf) Move(int){}
type Owner struct { Leaf; state []byte; Sample *Owner }
func (*Owner) Handle(fn func(*Owner)){}
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	prev := *handles
	*handles = true
	defer func() { *handles = prev }()
	path := filepath.Join(dir, "imports.zip")
	if err := run(path, dir, "", []string{"."}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != 2 || z.File[0].Name != "internal/llgo/wasmimports.gox" {
		t.Fatal("missing preload entry")
	}
	roots, err := interp.ReadImports(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Import("internal/llgo/wasmimports"); err == nil {
		t.Fatal("preload package visible")
	}
	p, err := roots.Import("example.org/host")
	if err != nil {
		t.Fatal(err)
	}
	owner := p.Scope().Lookup("Owner").Type()
	leaf := p.Scope().Lookup("Leaf").Type()
	if types.Comparable(owner) || !types.Comparable(leaf) {
		t.Fatal("changed comparability")
	}
	if !types.Identical(owner.Underlying().(*types.Struct).Field(2).Type(), types.NewPointer(owner)) {
		t.Fatal("lost recursive type identity")
	}
	if _, err := (&interp.Context{Imports: roots}).CheckPackage("main", map[string][]byte{
		"main.go": []byte(`package main
import "example.org/host"
func main(){ var p host.Owner; p.Move(1); p.Handle(func(q *host.Owner){q.Sample=&p}) }`),
	}); err != nil {
		t.Fatal(err)
	}
}
