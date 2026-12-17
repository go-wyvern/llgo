package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

const generatedLists = `package main
import "github.com/goplus/spx/v4"
type Stage struct {
	items, allowed spx.List
	index float64
}
func (this *Stage) tick() {
//line game.spx:25:1
	spx.Repeat(3, func() {
		if spx.Equal(this.items.At(int(this.index)-1), 11) && this.allowed.Contains(this.items.At(2)) {
			this.index++
		}
	})
//line game.spx:28:1
	this.index++
}
`

func TestOptimizeWebLists(t *testing.T) {
	src := []byte(generatedLists)
	want := strings.Replace(generatedLists, "spx.Equal(this.items.At(int(this.index)-1), 11)", "this.items.EqualIntAt(int(this.index)-1, 11)", 1)
	want = strings.Replace(want, "this.allowed.Contains(this.items.At(2))", "this.allowed.ContainsAt(&this.items, 2)", 1)
	got, err := optimizeWebLists(src)
	if err != nil || string(got) != want || string(src) != generatedLists {
		t.Fatalf("unexpected list rewrite: %v\n%s", err, got)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "game.go", got, parser.SkipObjectResolution); err != nil {
		t.Fatal(err)
	}
	again, err := optimizeWebLists(got)
	if err != nil || !bytes.Equal(again, got) {
		t.Fatalf("second rewrite changed source: %v\n%s", err, again)
	}
	if _, err := optimizeWebLists([]byte("package main\nfunc (")); err == nil {
		t.Fatal("missing parse error")
	}
}

func TestKeepWebLists(t *testing.T) {
	for _, tc := range []struct{ name, old, replacement string }{
		{"wrong package", "github.com/goplus/spx/v4", "example.org/spx"},
		{"renamed import", "import ", "import other "},
		{"other type", "spx.List", "other.List"},
		{"pointer field", "spx.List", "*spx.List"},
		{"embedded", "type Stage struct", "type Stage struct { *Base }; type Base struct"},
		{"value receiver", "this *Stage", "this Stage"},
		{"other receiver", "this *Stage", "this *Other"},
		{"different name", "this *Stage", "self *Stage"},
		{"shadow package", "tick()", "tick(spx Other)"},
		{"shadow receiver", "func() {", "func(this *Other) {"},
		{"short declaration", "if spx.", "this := sideEffect(); if spx."},
		{"range variable", "if spx.", "for _, this := range stages { _ = this }; if spx."},
		{"shadow int", "tick()", "tick(int func(float64) int)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := strings.Replace(generatedLists, tc.old, tc.replacement, 1)
			got, err := optimizeWebLists([]byte(input))
			if input == generatedLists || err != nil || string(got) != input {
				t.Fatalf("expected unchanged source: %v\n%s", err, got)
			}
		})
	}
}

func TestKeepUncertainWebListCalls(t *testing.T) {
	for _, call := range []string{
		"spx.Equal(this.items.At(next()), 1)",
		"spx.Equal(this.items.At(<-ch), 1)",
		"spx.Equal(this.items.At(i), x)",
		"spx.Equal(this.items.At(i), 256)",
		"spx.Equal(this.items.At(i), 1.0)",
		"spx.Equal(this.items.At(i), /* note */ 1)",
		"spx.Equal(this.items.At(i),\n//line game.spx:30:1\n1)",
		"other.Equal(this.items.At(i), 1)",
		"this.allowed.Contains(this.items.At(int(next())))",
		"this.allowed.Contains(other.items.At(i))",
		"other.allowed.Contains(this.items.At(i))",
		"this.allowed.Contains(this.unknown.At(i))",
		"this.unknown.Contains(this.items.At(i))",
		"go this.allowed.Contains(this.items.At(i))",
		"defer spx.Equal(this.items.At(i), 1)",
	} {
		input := strings.Split(generatedLists, "//line")[0] + call + "\n}"
		got, err := optimizeWebLists([]byte(input))
		if err != nil || string(got) != input {
			t.Errorf("changed %s: %v\n%s", call, err, got)
		}
	}
}
