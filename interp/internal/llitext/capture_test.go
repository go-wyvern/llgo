package llitext_test

import (
	"bytes"
	"strings"
	"testing"
)

func TestCaptureParameter(t *testing.T) {
	const source = `package main
import "example.org/demo"
type Counter struct { n int }
func (p *Counter) register(label string) {
 demo.Tick(func(){ p.n++; demo.SetUsername(label) })
}
func main(){ new(Counter).register("test") }`
	ir, err := compile(t, source)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ir, []byte("llgo.alloc")) || !bytes.Contains(ir, []byte(", i64 %p0, i64 %p1, i64 0, i64 0)")) {
		t.Fatalf("expected pointer and string captures by value:\n%s", ir)
	}
}

func TestCaptureSharing(t *testing.T) {
	const source = `package main
import "example.org/demo"
var escaped *int
func register(n int){ BODY }
func main(){register(1)}`
	for _, tt := range []struct {
		name, body string
		cell       bool
	}{
		{"read in nested callback", `demo.Tick(func(){demo.Tick(func(){demo.Iround(float64(n))})})`, false},
		{"write in nested callback", `demo.Tick(func(){demo.Tick(func(){n++})})`, true},
		{"write after registration", `demo.Tick(func(){demo.Iround(float64(n))}); n++`, true},
		{"write in sibling callback", `demo.Tick(func(){demo.Iround(float64(n))}); demo.Tick(func(){n++})`, true},
		{"address escapes", `demo.Tick(func(){demo.Iround(float64(n))}); escaped=&n`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ir, err := compile(t, strings.Replace(source, "BODY", tt.body, 1))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(ir, []byte("llgo.alloc")) != tt.cell {
				t.Fatalf("expected heap cell = %v:\n%s", tt.cell, ir)
			}
		})
	}
}
