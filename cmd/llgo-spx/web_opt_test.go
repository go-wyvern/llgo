package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

const generatedProcedure = `package main
import "github.com/goplus/spx/v4"

type Stage struct { spx.Game; count int }

func (this *Stage) _xgodeco_note(text string) {
	//line stage.spx:15:1
	this.Stop(spx.ThisScript)
}
//line stage.spx:14:1
func (this *Stage) note(text string) {
	spx.Procedure(func() {
		this._xgodeco_note(text)
		return
	})
	return
}
//line stage.spx:18:1
func (this *Stage) start() {
	this.note(sideEffect())
	this._xgodeco_note("stop")
}
`

func TestOptimizeWebProcedure(t *testing.T) {
	src := []byte(generatedProcedure)
	got, err := optimizeWebSource(src)
	if err != nil {
		t.Fatal(err)
	}
	if string(src) != generatedProcedure {
		t.Fatal("modified input")
	}
	start := strings.Index(generatedProcedure, "spx.Procedure(")
	end := strings.Index(generatedProcedure, "})") + 2
	if len(got) != len(src) || !bytes.Equal(got[:start], src[:start]) || !bytes.Equal(got[end:], src[end:]) {
		t.Fatal("changed code outside the wrapper, including call sites or the underlying method")
	}
	if string(bytes.TrimSpace(got[start:end])) != "_ = &this.Game" {
		t.Fatalf("expected a nil receiver check, got %s", got)
	}
	for i, b := range src {
		if b == '\n' && got[i] != b {
			t.Fatalf("lost newline at byte %d", i)
		}
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "game.go", got, parser.SkipObjectResolution); err != nil {
		t.Fatal(err)
	}
}

func TestKeepWebProcedures(t *testing.T) {
	for _, tc := range []struct{ name, old, replacement string }{
		{"wrong package", "github.com/goplus/spx/v4", "example.org/spx"},
		{"renamed import", "import ", "import other "},
		{"shadowed import", "note(text string)", "note(spx string)"},
		{"shadowed local", "spx.Procedure(", "spx := fake(); spx.Procedure("},
		{"custom Stop", "type Stage", "func (*Stage) Stop(spx.StopKind) {}\ntype Stage"},
		{"field Stop", "count int", "Stop func(spx.StopKind)"},
		{"embedded pointer", "spx.Game", "*spx.Game"},
		{"different receiver", "*Stage) _xgodeco", "*Other) _xgodeco"},
		{"other kind", "spx.ThisScript", "spx.AllStop"},
		{"extra work in method", "this.Stop", "this.count++; this.Stop"},
		{"extra work in closure", "this._xgodeco_note(text)", "this.count++; this._xgodeco_note(text)"},
		{"extra work in wrapper", "spx.Procedure", "this.count++; spx.Procedure"},
		{"argument effects", "this._xgodeco_note(text)", "this._xgodeco_note(sideEffect())"},
		{"different decorator", "spx.Procedure", "spx.Warp"},
		{"source directive", "this._xgodeco_note(text)", "\n//line stage.spx:16:1\nthis._xgodeco_note(text)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Replace(generatedProcedure, tc.old, tc.replacement, 1)
			if src == generatedProcedure {
				t.Fatal("invalid test case")
			}
			got, err := optimizeWebSource([]byte(src))
			if err != nil || string(got) != src {
				t.Fatalf("expected unchanged source, got %s, %v", got, err)
			}
		})
	}
}

func TestInvalidWebProcedure(t *testing.T) {
	if _, err := optimizeWebSource([]byte("package main\nfunc (")); err == nil {
		t.Fatal("expected a parse error")
	}
}
