//go:build llgo && js && wasm && llgo.lli

package main

import (
	"reflect"
	"runtime"

	"github.com/xgo-dev/llgo/interp"
)

type Base struct{ n int }

func (b *Base) base() *Base { return b }
func (b *Base) Set(n int)   { b.n = n }

type Guest interface {
	base() *Base
	Main()
}

var previous Guest
var stop = new(int)

func Stop() { panic(stop) }
func Try(f func()) {
	defer func() {
		if recover() != stop {
			panic("wrong panic token")
		}
	}()
	f()
}

func Run(g Guest) {
	if previous != nil {
		previous.Main()
		if previous.base().n != 42 {
			panic("callback from previous module")
		}
	}
	g.Main()
	src := reflect.ValueOf(g).Elem()
	clone := reflect.New(src.Type())
	clone.Elem().Set(src)
	other := clone.Interface().(Guest)
	runtime.GC()
	other.Main()
	other.Main()
	g.Main()
	if g.base().n != 41 || other.base().n != 42 {
		panic("missing or shared script state")
	}
	previous = other
}

func checkClasses(c *interp.Context) {
	interp.RegisterLLIType("example.org/host.Base", (*Base)(nil))
	interp.RegisterLLIFunc("example.org/host.Run", Run)
	interp.RegisterLLIFunc("example.org/host.Try", Try)
	interp.RegisterLLIFunc("example.org/host.Stop", Stop)
	host, err := c.CheckPackage("example.org/host", map[string][]byte{"host.go": []byte(`package host
type Base struct{}
func (b *Base) base() *Base
func (b *Base) Set(n int)
type Guest interface{base() *Base; Main()}
func Try(fn func())
func Stop()
func Run(g Guest)`)})
	if err != nil {
		panic(err)
	}
	c.Imports = interp.Imports{host.Types.Path(): host.Types}
	ir, err := c.Compile("classes.go", []byte(`package main
import "example.org/host"
type Script struct { host.Base; count int }
func (s *Script) Main() { s.count++; s.Set(s.count) }
func main() { host.Try(func(){host.Stop()}); s := new(Script); s.count = 39; host.Run(s) }`))
	if err != nil {
		panic(err)
	}
	c.Imports = nil
	c.Mode = interp.JIT
	for range 2 {
		old := previous
		if _, err := c.Run(ir); err != nil {
			panic(err)
		}
		if previous == old {
			panic("missing host callback")
		}
	}
	previous = nil
	println("classes ok")
}
