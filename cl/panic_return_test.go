package cl

import (
	"testing"

	"golang.org/x/tools/go/ssa"
)

func TestVoidTailCall(t *testing.T) {
	pkg := buildLinkOnceSSAPackage(t, `package p
var count int
func effect() { count++ }
func number() int { return count }
func tail() { effect() }
func work() { effect(); count++ }
func discard() { number() }
func forward() int { return number() }
func twice() { effect(); effect() }
`)
	for name, want := range map[string][]bool{
		"tail": {true}, "work": {false}, "discard": {false}, "forward": {false}, "twice": {false, true},
	} {
		i := 0
		for _, block := range pkg.Func(name).Blocks {
			for _, instr := range block.Instrs {
				if call, ok := instr.(*ssa.Call); ok {
					if i >= len(want) || voidTailCall(block, &call.Call) != want[i] {
						t.Fatalf("%s: unexpected tail status for call %d", name, i)
					}
					i++
				}
			}
		}
		if i != len(want) {
			t.Errorf("%s: got %d calls, want %d", name, i, len(want))
		}
	}
}
