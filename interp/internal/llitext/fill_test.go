package llitext_test

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func TestLargeVariadicFill(t *testing.T) {
	src := `package main
import "example.org/demo"
func main() { demo.Log(` + strings.Repeat("12,", 6000) + `) }`
	ir, err := compile(t, src)
	if err != nil {
		t.Fatal(err)
	}
	// One allocation, one box, one slice and one host call.
	if got := bytes.Count(ir, []byte("call i64 @llgo_invoke")); got != 4 ||
		bytes.Count(ir, []byte("call void @llgo.fill.words")) != 1 ||
		!bytes.Contains(ir, []byte(", i32 6000, i64 ")) || len(ir) > 4096 {
		t.Fatalf("expected a single fill, got %d host calls and %d bytes", got, len(ir))
	}
	if exe, err := exec.LookPath("llvm-as"); err == nil {
		cmd := exec.Command(exe, "-o", "-", "-")
		cmd.Stdin = bytes.NewReader(ir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
}

func TestFillBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		runs       int
	}{
		{"two runs", "a[0]=1; a[1]=1; a[2]=1; a[3]=1; a[4]=2; a[5]=2; a[6]=2; a[7]=2", 2},
		{"different values", "a[0]=1; a[1]=1; a[2]=2; a[3]=2", 0},
		{"different types", "a[0]=1; a[1]=1; a[2]=int64(1); a[3]=int64(1)", 0},
		{"gap", "a[0]=1; a[1]=1; a[3]=1; a[4]=1", 0},
		{"different destinations", "a[0]=1; a[1]=1; b[2]=1; b[3]=1", 0},
		{"host call", "a[0]=1; a[1]=1; demo.Log(1); a[2]=1; a[3]=1", 0},
		{"branch", "a[0]=1; a[1]=1; if v>0 { a[2]=1; a[3]=1 }", 0},
		{"nonconstant", "a[0]=v; a[1]=v; a[2]=v; a[3]=v", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := `package main
import "example.org/demo"
func set(a,b *[8]any,v int) { ` + tc.body + ` }
func main() { demo.Log() }`
			ir, err := compile(t, src)
			if err != nil {
				t.Fatal(err)
			}
			if got := bytes.Count(ir, []byte("call void @llgo.fill.words")); got != tc.runs {
				t.Fatalf("got %d fills, want %d:\n%s", got, tc.runs, ir)
			}
			if bytes.Contains(ir, []byte("define internal void @llgo.fill.words")) != (tc.runs > 0) {
				t.Fatal("unexpected helper emission")
			}
		})
	}
}
