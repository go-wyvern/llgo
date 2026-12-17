//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp

import "testing"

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
