package main

import (
	"runtime"
	"time"

	"github.com/xgo-dev/llgo/interp/testdata/dynamic/shared"
)

const size = 64 << 10

type block [size]byte

var saved [32]*block
var started bool

//go:noinline
func publish(i int) {
	p := new(block)
	p[0], p[size-1] = byte(i+1), byte(255-i)
	saved[i] = p
}

//go:noinline
func heapBytes() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

//go:noinline
func check() {
	for i, p := range saved {
		if p[0] != byte(i+1) || p[size-1] != byte(255-i) {
			panic("lost dynamic global")
		}
		saved[i] = nil
	}
}

type Local struct {
	shared.Counter
	Label string
}

//go:noinline
func catchHostPanic() (ok bool) {
	defer func() { ok = recover() == 42 }()
	shared.Raise(42)
	return false
}

func main() {
	if !catchHostPanic() {
		panic("lost host panic")
	}
	if !shared.Bytes([]byte{42}) {
		panic("different []byte descriptor")
	}
	x := &Local{Counter: shared.Counter{Value: 40}, Label: "test"}
	y := shared.Clone(x).(*Local)
	if y.Label != "test" || y.Value != 42 || x.Value != 40 || !shared.IsCurrent(shared.Get()) {
		panic("type identity or clone")
	}

	if started {
		panic("dynamic globals reused")
	}
	started = true
	if shared.Get() != &shared.Current || shared.Initialized != 1 {
		panic("different host state")
	}
	shared.Get().Add(12)
	runtime.GC()
	baseline := heapBytes()
	for i := range saved {
		publish(i)
	}
	// Most of the pointers are now reachable only through relocated data.
	local := new(block)
	local[0] = 42
	runtime.GC()
	runtime.GC()
	if local[0] != 42 {
		panic("lost local")
	}
	live := heapBytes()
	if live < baseline+30*size {
		panic("live objects collected")
	}
	check()
	total := 40
	shared.Subscribe(func(delta int) int {
		local := delta
		done := make(chan int)
		go func() { runtime.Gosched(); time.Sleep(time.Millisecond); done <- local }()
		total += <-done
		return total
	})
	runtime.GC()
	runtime.GC()
	// The collector is conservative. Some stale addresses can remain on
	// fiber stacks, but clearing these roots should free at least half.
	if heapBytes()+16*size > live {
		panic("dynamic objects not reclaimed")
	}
}
