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

//go:noinline
func raiseBlock(value byte) {
	p := new(block)
	p[0], p[size-1] = value, ^value
	shared.Raise(p)
}

//go:noinline
func catchNested(value byte) (ok bool) {
	defer func() {
		// The payload's allocating frame is gone. Preserve the pending
		// outer panic across both an independent panic and a collection.
		inner := catchHostPanic()
		runtime.GC()
		p, valid := recover().(*block)
		ok = inner && valid && p[0] == value && p[size-1] == ^value && recover() == nil
	}()
	raiseBlock(value)
	return false
}

//go:noinline
func replacePanic() {
	defer shared.Raise(43)
	shared.Raise(41)
}

//go:noinline
func catchReplacement() (ok bool) {
	defer func() { ok = recover() == 43 }()
	replacePanic()
	return false
}

//go:noinline
func beforeDefer(call func()) {
	call()
	defer func() { recover() }()
}

func checkGuards() {
	// Host guard -> captured side closure -> host panic.
	n := 42
	if v, returned := shared.Guard(func() { shared.Raise(n) }); v != n || returned {
		panic("tail panic resumed the guard")
	}
	if v, returned := shared.Guard(func() { runtime.Gosched(); panic(43) }); v != 43 || returned {
		panic("lost panic after suspension")
	}
	if v, returned := shared.Guard(replacePanic); v != 43 || returned {
		panic("guard skipped a defer")
	}
	if v, returned := shared.Guard(func() { beforeDefer(func() { panic(44) }) }); v != 44 || returned {
		panic("panic reached an inactive defer")
	}

	// Same code pointer, but the recursive invocation is not in tail position.
	var recurse func()
	entered, resumed := false, false
	recurse = func() {
		if entered {
			panic(45)
		}
		entered = true
		recurse()
		resumed = true
	}
	if v, returned := shared.Guard(recurse); v != 45 || returned || resumed {
		panic("non-tail callback resumed")
	}
	if v, returned := shared.Guard(func() { shared.Raise(46); resumed = true }); v != 46 || returned || resumed {
		panic("non-tail host call resumed")
	}
	if v, returned := shared.Guard(func() {
		defer func() {
			inner, ok := shared.Guard(func() {})
			if inner != nil || !ok || recover() != 47 {
				panic("guard consumed a suspended panic")
			}
		}()
		panic(47)
	}); v != nil || !returned {
		panic("panic escaped inner recovery")
	}
	if v, returned := shared.Guard(nil); v == nil || returned {
		panic("lost nil callback panic")
	}
	if v, returned := shared.Guard(func() { panic(nil) }); v == nil || returned {
		panic("lost nil panic")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		shared.Guard(runtime.Goexit)
		resumed = true
	}()
	<-done
	if resumed {
		panic("guard resumed after Goexit")
	}
	if v, returned := shared.Guard(func() {}); v != nil || !returned {
		panic("stale panic on normal return")
	}
}

// Keep a batch of suspended fibers live across a collection, then reuse
// their storage in the next batch. The only saved pointer into each block
// is an interior pointer on the suspended stack.
//
//go:noinline
func interior(i byte) *byte {
	p := new(block)
	p[size-7] = i
	return &p[size-7]
}

func checkFibers() {
	const batch = 24
	for round := range 2 {
		ready, resume, done := make(chan bool), make(chan bool), make(chan byte)
		for i := range batch {
			go func(i byte) {
				p := interior(i)
				ready <- true
				<-resume
				done <- *p
			}(byte(round*batch + i + 1))
		}
		for range batch {
			<-ready
		}
		runtime.GC()
		close(resume)
		var seen [batch]bool
		for range batch {
			idx := int(<-done) - round*batch - 1
			if idx < 0 || idx >= batch || seen[idx] {
				panic("damaged suspended fiber root")
			}
			seen[idx] = true
		}
		runtime.Gosched()
	}
}

func main() {
	checkFibers()
	checkBoxes()
	checkGuards()
	for i := range 2 {
		if !catchNested(byte(i + 1)) {
			panic("lost nested panic or its payload")
		}
		if !catchReplacement() || !catchHostPanic() {
			panic("lost replacement or subsequent host panic")
		}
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

type wrapped struct{ value any }
type other struct{ value any }

//go:noinline
func box(value any) any { return wrapped{value} }

func checkBoxes() {
	data := []byte{41}
	inner := any(data)
	a, b := box(inner), box(inner)
	nilBox := box(nil)
	var typed *int
	p := box(typed)
	q := box((*byte)(nil))
	runtime.GC()
	data[0]++
	if box(inner).(wrapped).value.([]byte)[0] != 42 || a.(wrapped).value.([]byte)[0] != 42 || b.(wrapped).value.([]byte)[0] != 42 ||
		nilBox.(wrapped).value != nil || p.(wrapped).value != typed || q.(wrapped).value != (*byte)(nil) {
		panic("lost interface contents")
	}
	if _, ok := a.(other); ok {
		panic("lost wrapper type")
	}
}
