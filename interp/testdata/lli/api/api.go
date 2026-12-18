// Package api is an ordinary Go host with a method and a live Go heap.
package api

import (
	"runtime"
	"time"
)

type Counter struct {
	n    int
	data []byte
}

func New(n int) *Counter { return &Counter{n: n, data: []byte{40, 2}} }
func (c *Counter) Add(n int) int {
	runtime.GC()
	if int(c.data[0])+int(c.data[1]) != 42 {
		panic("lost host data")
	}
	c.n += n
	return c.n
}

var pending func(int) int

func Subscribe(fn func(int) int) { pending = fn }
func Send(n int) int             { return pending(n) }
func WaitNextFrame()             { runtime.GC(); time.Sleep(time.Millisecond); runtime.GC() }
func Raise()                     { panic("host panic") }
