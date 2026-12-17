package interp

import (
	"reflect"
	"testing"
)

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
		nil, 42, (func())(nil), func(*int) {}, func(ID) {}, func(map[string]int) {},
		func(...*int) {}, func() *int { return nil }, func() (error, int) { return nil, 0 },
		func(func(func())) {}, func(func() *int) {},
	} {
		if err := ctx.RegisterPackage(HostPackage{Path: "x", Name: "x", Funcs: map[string]any{"F": bad}}); err == nil {
			t.Errorf("accepted %T", bad)
		}
	}
	if len(ctx.hosts) != 0 {
		t.Fatal("failed registration changed the context")
	}
}

type hostActor struct{ n int }

func TestRegisterObjects(t *testing.T) {
	typ := reflect.TypeFor[*hostActor]()
	methods := map[string]any{
		"Watch": func(*hostActor, func(*hostActor) (*hostActor, error)) func() { return nil },
	}
	pkg := HostPackage{
		Path: "example.org/world", Name: "world",
		Objects: map[string]HostObject{"Actor": {Type: typ, Methods: methods}},
		Funcs:   map[string]any{"Lookup": func(int) *hostActor { return nil }},
	}
	c := NewContext()
	if err := c.RegisterPackage(pkg); err != nil {
		t.Fatal(err)
	}
	delete(methods, "Watch")
	delete(pkg.Objects, "Actor")
	reg := c.hosts[pkg.Path]
	if reg.Objects["Actor"].Methods["Watch"] == nil {
		t.Fatal("did not copy object and method maps")
	}
	if got := reg.calls["Actor.Watch"]; !got.event || got.signature != "func(*Actor, func(*Actor) (*Actor, error)) func()" {
		t.Fatalf("event signature = %q, event = %v", got.signature, got.event)
	}
}

func TestInvalidHostObjects(t *testing.T) {
	typ := reflect.TypeFor[*hostActor]()
	obj := HostObject{Type: typ}
	for _, objects := range []map[string]HostObject{
		{"actor": obj},
		{"Actor": {}},
		{"Actor": {Type: typ.Elem()}},
		{"Actor": {Type: reflect.TypeFor[*struct{}]()}},
		{"Actor": {Type: reflect.TypeFor[*int]()}},
		{"Actor": obj, "Other": obj},
		{"Find": obj},
	} {
		if err := NewContext().RegisterPackage(HostPackage{Path: "x", Name: "x", Objects: objects, Funcs: map[string]any{"Find": func() {}}}); err == nil {
			t.Fatalf("accepted invalid objects %v", objects)
		}
	}
	for _, methods := range []map[string]any{
		{"move": func(*hostActor) {}},
		{"Move": func() {}},
		{"Move": func(int, *hostActor) {}},
		{"Move": func(*hostActor, *int) {}},
		{"Watch": func(*hostActor) func() { return nil }},
		{"Watch": func(*hostActor, func()) (func(), error) { return nil, nil }},
		{"Watch": func(*hostActor, func() func()) func() { return nil }},
	} {
		obj.Methods = methods
		if err := NewContext().RegisterPackage(HostPackage{Path: "x", Name: "x", Objects: map[string]HostObject{"Actor": obj}}); err == nil {
			t.Fatalf("accepted invalid methods %v", methods)
		}
	}
}

type hostKey int64
type hiddenAPI interface{ hidden() }
type invalidAPI interface{ Set(map[string]int) }

func TestBrowserTypeRegistration(t *testing.T) {
	types := map[string]reflect.Type{"Key": reflect.TypeFor[hostKey]()}
	c := NewContext()
	if err := c.RegisterPackage(HostPackage{
		Path: "events", Name: "events", Types: types,
		Funcs: map[string]any{
			"Press": Async(func([]hostKey, func() bool, func(hostKey)) func() { return nil }),
			"Next":  Await(func(int, func(float64)) func() { return nil }),
			"Send":  func(string, ...any) []any { return nil },
		},
	}); err != nil {
		t.Fatal(err)
	}
	delete(types, "Key")
	reg := c.hosts["events"]
	if !reg.browserOnly || reg.Types["Key"] == nil || reg.calls["Press"].mode != asyncEvent || reg.calls["Next"].mode != awaitCall {
		t.Fatal("incomplete browser registration")
	}
	if got := reg.typeName(reg.calls["Send"].fn.Type()); got != "func(string, ...any) []any" {
		t.Fatalf("variadic signature: %q", got)
	}
}

func TestInvalidBrowserBindings(t *testing.T) {
	k := reflect.TypeFor[hostKey]()
	for _, types := range []map[string]reflect.Type{
		{"key": k}, {"ID": k, "Key": k}, {"Key": nil}, {"Key": reflect.TypeFor[int]()},
		{"Actor": reflect.TypeFor[hostActor]()}, {"API": reflect.TypeFor[hiddenAPI]()},
		{"API": reflect.TypeFor[invalidAPI]()}, {"F": k},
	} {
		if err := NewContext().RegisterPackage(HostPackage{Path: "x", Name: "x", Types: types, Funcs: map[string]any{"F": func() {}}}); err == nil {
			t.Errorf("accepted invalid named types %v", types)
		}
	}
	for _, bad := range []any{
		Async(nil), Async(func(func()) {}), Async(func(func(int) bool) func() { return nil }),
		Await(func(func() int) func() { return nil }), Await(func(func(), int) func() { return nil }),
		Await(func(func(), func()) func() { return nil }), Await(func(func()) {}),
		func([]hostKey) {}, func([]map[string]int) {}, func([][]string) {}, func(func(...int)) {},
	} {
		if err := NewContext().RegisterPackage(HostPackage{Path: "x", Name: "x", Funcs: map[string]any{"F": bad}}); err == nil {
			t.Errorf("accepted invalid binding %T", bad)
		}
	}
}

func TestBrowserSignatureCompatibility(t *testing.T) {
	type replacement int64
	type wrongWidth int32
	type extra string
	type reader interface{ Read() hostKey }
	type changed interface{ Read() wrongWidth }
	sig := func(fn any, types map[string]reflect.Type) string {
		c := NewContext()
		if err := c.RegisterPackage(HostPackage{Path: "events", Name: "events", Types: types, Funcs: map[string]any{"Send": fn}}); err != nil {
			t.Fatal(err)
		}
		return c.hosts["events"].calls["Send"].signature
	}
	original := sig(func([]hostKey) {}, map[string]reflect.Type{"Key": reflect.TypeFor[hostKey]()})
	rebound := sig(func([]replacement) {}, map[string]reflect.Type{"Key": reflect.TypeFor[replacement](), "Extra": reflect.TypeFor[extra]()})
	if original != rebound {
		t.Fatal("host implementation or unrelated type changed the signature")
	}
	if original == sig(func([]wrongWidth) {}, map[string]reflect.Type{"Key": reflect.TypeFor[wrongWidth]()}) {
		t.Fatal("accepted different scalar widths")
	}
	if sig(func(reader) {}, map[string]reflect.Type{"Reader": reflect.TypeFor[reader](), "Key": reflect.TypeFor[hostKey]()}) == sig(func(changed) {}, map[string]reflect.Type{"Reader": reflect.TypeFor[changed](), "Key": reflect.TypeFor[wrongWidth]()}) {
		t.Fatal("ignored the interface method result type")
	}
	register := func(func()) func() { return nil }
	if sig(register, nil) == sig(Async(register), nil) || sig(Async(register), nil) == sig(Await(register), nil) {
		t.Fatal("ignored the callback mode")
	}
}
