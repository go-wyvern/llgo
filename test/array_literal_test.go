package test

import (
	"runtime"
	"testing"
)

type literalTag int

func literalArgs(values ...any) []any { return values }

func newBoxedLiteral() []any {
	return literalArgs(
		1, literalTag(1), int64(-1), uint64(1<<64-1),
		1, 2, 3, 4, 5, 6, 7, 8, 9, 10,
		1, 2, 3, 4, 5, 6, 7, 8, 9, 10,
		1, 2, 3, 4, 5, 6, 7, 8,
	)
}

func newScalarLiteral() *[32]int {
	return &[32]int{
		1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16,
		17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32,
	}
}

func TestArrayLiteralOwnership(t *testing.T) {
	a, b := newBoxedLiteral(), newBoxedLiteral()
	for i := range a {
		a[i] = new(int)
		*a[i].(*int) = i
	}
	runtime.GC()
	for i := range a {
		if *a[i].(*int) != i {
			t.Fatalf("lost pointer at index %d", i)
		}
	}
	if b[0] != 1 || b[1] != literalTag(1) || b[2] != int64(-1) || b[3] != uint64(1<<64-1) {
		t.Fatal("boxed literal lost its dynamic types or values")
	}
	for i, v := range b[4:] {
		if v != i%10+1 {
			t.Fatalf("wrong boxed value at index %d", i+4)
		}
	}
	x, y := newScalarLiteral(), newScalarLiteral()
	x[0] = 33
	if x[0] != 33 || y[0] != 1 || y[31] != 32 {
		t.Fatal("scalar literal should have independent writable storage")
	}
}
