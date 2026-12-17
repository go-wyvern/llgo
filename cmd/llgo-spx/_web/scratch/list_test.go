package scratch

import (
	"math"
	"testing"
)

func TestCompiledListQueries(t *testing.T) {
	large := int(^uint(0) >> 1)
	values := []any{nil, false, true, "", " ", "10", 0, 9, 10, -1, 10.0, math.Nextafter(10, 11),
		math.NaN(), "hello", "HELLO", WrapValue(10), WrapValue(WrapValue(10)), large, large - 1}
	old := listRandomInt31n
	t.Cleanup(func() { listRandomInt31n = old })
	calls := 0
	listRandomInt31n = func(n int32) int32 { calls++; return n - 1 }
	for _, item := range values {
		source := List{data: []any{item}}
		for _, i := range []int{0, 1, ListInvalid, ListRandom, ListLast} {
			for _, target := range []int{0, 10, 255} {
				calls = 0
				got := source.EqualIntAt(i, target)
				if calls > 1 || got != Equal(source.At(i), target) {
					t.Fatalf("EqualIntAt(%d,%d), item %#v", i, target, item)
				}
			}
			for _, other := range values {
				dest := List{data: []any{other}}
				calls = 0
				got := dest.ContainsAt(&source, i)
				if calls > 1 || got != dest.Contains(source.At(i)) {
					t.Fatalf("ContainsAt(%d), item %#v, other %#v", i, item, other)
				}
			}
		}
	}
}
