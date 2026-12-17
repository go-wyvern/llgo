// Package shared is linked into the host, not the script.
package shared

type Counter struct{ Value int }

var Current Counter
var Initialized int

func init() { Initialized++ }

//go:noinline
func Get() *Counter { return &Current }

//go:noinline
func (c *Counter) Add(delta int) int { c.Value += delta; return c.Value }
