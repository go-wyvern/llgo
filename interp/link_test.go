package interp

import (
	"reflect"
	"testing"
)

type linkBase struct{ value int }

func (b *linkBase) Move(n int) int              { b.value += n; return b.value }
func (*linkBase) private()                      {}
func (*linkBase) Unsupported(map[string]string) {}
func (*linkBase) Only(f func())                 { f() }

type linkItem struct {
	linkBase
	cb func()
}

func (i *linkItem) OnTick(f func())          { i.cb = f }
func (i *linkItem) OnClose(f func()) func()  { i.cb = f; return func() { i.cb = nil } }
func (*linkItem) OnQuery(f func() bool) bool { return f() }

type linkService struct{ item linkItem }

func (s *linkService) Lookup() *linkItem { return &s.item }
func (s *linkService) Sum(nums ...int) int {
	var sum int
	for _, n := range nums {
		sum += n
	}
	return sum
}

func TestLinkPackage(t *testing.T) {
	pkg := HostPackage{Path: "example.org/auto", Name: "auto", Objects: map[string]HostObject{"Item": {Type: reflect.TypeFor[*linkItem]()}}}
	s := new(linkService)
	c := NewContext()
	if err := c.LinkPackage(pkg, s); err != nil {
		t.Fatal(err)
	}
	if pkg.Funcs != nil || pkg.Objects["Item"].Methods != nil {
		t.Fatal("changed caller's package")
	}
	reg := c.hosts[pkg.Path]
	item := reg.Funcs["Lookup"].(func() *linkItem)()
	if item != &s.item || reg.Funcs["Sum"].(func(...int) int)(1, 2) != 3 {
		t.Fatal("missing package receiver")
	}
	if n := reg.Objects["Item"].Methods["Move"].(func(*linkItem, int) int)(item, 7); n != 7 {
		t.Fatal(n)
	}
	for _, key := range []string{"Item.private", "Item.Unsupported"} {
		if _, ok := reg.calls[key]; ok {
			t.Errorf("unexpected binding %s", key)
		}
	}
	for _, key := range []string{"Item.Only", "Item.OnQuery"} {
		if call, ok := reg.calls[key]; !ok || call.event {
			t.Errorf("expected synchronous %s", key)
		}
	}
	for _, key := range []string{"Item.OnTick", "Item.OnClose"} {
		call := reg.calls[key]
		if !call.event || call.mode != asyncEvent || call.signature != "async func(*Item, func()) func()" {
			t.Fatalf("bad event %s: %q", key, call.signature)
		}
		hit := false
		off := call.fn.Interface().(func(*linkItem, func()) func())(item, func() { hit = true })
		item.cb()
		if !hit {
			t.Fatal("lost handler")
		}
		if key == "Item.OnClose" {
			off()
			if item.cb != nil {
				t.Fatal("lost cleanup")
			}
		} else if off != nil {
			t.Fatal("unexpected host cleanup")
		}
	}
	// Manual registration remains an allowlist, even for the same type.
	plain := NewContext()
	if err := plain.RegisterPackage(pkg); err != nil {
		t.Fatal(err)
	}
	if len(plain.hosts[pkg.Path].calls) != 0 {
		t.Fatal("RegisterPackage unexpectedly linked methods")
	}
}

func TestLinkOverrides(t *testing.T) {
	pkg := HostPackage{Path: "example.org/a", Name: "a", Funcs: map[string]any{"Sum": func() int { return 9 }},
		Objects: map[string]HostObject{"Item": {Type: reflect.TypeFor[*linkItem](), Methods: map[string]any{"Move": func(*linkItem) {}}}}}
	c := NewContext()
	if err := c.LinkPackage(pkg, new(linkService)); err != nil {
		t.Fatal(err)
	}
	reg := c.hosts[pkg.Path]
	if reg.calls["Item.Move"].signature != "func(*Item)" || reg.Funcs["Sum"].(func() int)() != 9 {
		t.Fatal("overwrote explicit bindings")
	}
	if err := NewContext().LinkPackage(pkg, (*linkService)(nil)); err == nil {
		t.Fatal("accepted nil receiver")
	}
}

func TestLinkAdapt(t *testing.T) {
	pkg := HostPackage{
		Path: "example.org/tools", Name: "tools",
		Objects: map[string]HostObject{"Item": {Type: reflect.TypeFor[*linkItem]()}},
		Adapt: func(name string, method any) any {
			switch name {
			case "Item.Move":
				move := method.(func(*linkItem, int) int)
				return Await(func(i *linkItem, n int, resume func(int)) func() {
					resume(move(i, n))
					return nil
				})
			case "Sum":
				return nil
			}
			return method
		},
	}
	c := NewContext()
	if err := c.LinkPackage(pkg, new(linkService)); err != nil {
		t.Fatal(err)
	}
	calls := c.hosts[pkg.Path].calls
	if _, ok := calls["Sum"]; ok || calls["Item.Move"].mode != awaitCall || calls["Item.OnTick"].mode != asyncEvent {
		t.Fatal("unexpected adapted methods")
	}
}

func TestImportConflicts(t *testing.T) {
	a := HostPackage{Path: "example.org/a", ImportPath: "example.org/first", Name: "a", Source: []byte("package a")}
	for _, alias := range []string{"../bad", "C", "unsafe", wirePath, a.ImportPath, a.Path} {
		c := NewContext()
		if err := c.RegisterPackage(a); err != nil {
			t.Fatal(err)
		}
		b := a
		b.Path, b.ImportPath = "example.org/b", alias
		if err := c.RegisterPackage(b); err == nil {
			t.Errorf("accepted ambiguous or invalid import %q", alias)
		}
	}
}
