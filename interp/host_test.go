package interp

import "testing"

func TestRegisterPackage(t *testing.T) {
	pkg := HostPackage{
		Path: "example.org/tool/v4", Name: "tool",
		Source: []byte("package tool; const N = 42"),
		Funcs: map[string]any{
			"Set":  func(string, []byte) {},
			"Walk": func(func(int) (bool, error)) error { return nil },
		},
	}
	ctx := NewContext()
	if err := ctx.RegisterPackage(pkg); err != nil {
		t.Fatal(err)
	}
	if err := ctx.RegisterPackage(pkg); err == nil {
		t.Fatal("accepted duplicate registration")
	}
	if err := NewContext().RegisterPackage(pkg); err != nil {
		t.Fatal("registration leaked to another context:", err)
	}
	delete(pkg.Funcs, "Set")
	pkg.Source[0] = 'X'
	if got := ctx.hosts[pkg.Path]; got.Funcs["Set"] == nil || got.Source[0] != 'p' {
		t.Fatal("registered caller-owned data without copying")
	}
}

func TestInvalidHostPackage(t *testing.T) {
	ctx := NewContext()
	for _, pkg := range []HostPackage{
		{Path: "../x", Name: "x", Source: []byte("package x")},
		{Path: wirePath, Name: "x", Source: []byte("package x")},
		{Path: "x", Name: "main", Source: []byte("package main")},
		{Path: "x", Name: "x"},
		{Path: "x", Name: "x", Source: []byte("package other")},
		{Path: "x", Name: "x", Source: []byte("package x; func F(")},
		{Path: "x", Name: "x", Funcs: map[string]any{"unexported": func() {}}},
		{Path: "x", Name: "x", Funcs: map[string]any{"Foo()": func() {}}},
	} {
		if err := ctx.RegisterPackage(pkg); err == nil {
			t.Errorf("accepted invalid package %q", pkg.Path)
		}
	}
	type ID int
	for _, bad := range []any{
		nil, 42, (func())(nil), func(*int) {}, func(ID) {}, func(any) {},
		func(...string) {}, func() *int { return nil }, func() (error, int) { return nil, 0 },
		func(func(func())) {}, func(func() any) {},
	} {
		if err := ctx.RegisterPackage(HostPackage{Path: "x", Name: "x", Funcs: map[string]any{"F": bad}}); err == nil {
			t.Errorf("accepted %T", bad)
		}
	}
	if len(ctx.hosts) != 0 {
		t.Fatal("failed registration changed the context")
	}
}
