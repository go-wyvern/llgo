package interp

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"reflect"
	"strings"

	"golang.org/x/mod/module"
)

// HostPackage makes a package available to scripts by its Go import path.
// Funcs maps exported names to functions in the embedding Go program.
// Source optionally supplies a Go file compiled into the guest package.
// It can define types, methods and helpers that call the registered functions.
type HostPackage struct {
	Path, Name string
	Funcs      map[string]any
	Objects    map[string]HostObject
	Source     []byte
}

// HostObject exposes an opaque pointer type to a js/wasm script. Type is
// reflect.TypeFor[*T]() for a named struct T. Methods maps exported names
// to method expressions such as (*T).Move or functions taking *T first.
// Only explicitly registered methods are callable.
type HostObject struct {
	Type    reflect.Type
	Methods map[string]any
}

const wirePath = "llgo.host/bridge"

type hostPackages map[string]registeredPackage

type registeredPackage struct {
	HostPackage
	calls       map[string]hostFunction
	browserOnly bool
}

type hostFunction struct {
	fn        reflect.Value
	signature string
	event     bool
}

// RegisterPackage adds a trusted package to this context. Register before
// compiling or running. Prepared interpreters retain their original bindings.
// Functions accept and return built-in booleans, signed and unsigned integers
// (except uintptr), floats, strings and []byte by value. The last result may
// also be error (message only).
// On js/wasm, functions, methods and callbacks can also use pointers from
// Objects in the same package. The script sees opaque, run-local proxies.
//
// Callback arguments are synchronous and valid only during the call unless
// the host function or method returns a single func(). This js/wasm form
// subscribes the callbacks until the script calls the returned function or
// RunIR ends. The host's returned function (if non-nil) removes the handlers.
// Keep main alive to receive events. All handlers must return promptly.
func (c *Context) RegisterPackage(pkg HostPackage) error {
	if err := module.CheckImportPath(pkg.Path); err != nil {
		return fmt.Errorf("interp: %w", err)
	}
	if _, _, ok := module.SplitPathVersion(pkg.Path); !ok {
		return fmt.Errorf("interp: invalid host module path %q", pkg.Path)
	}
	if pkg.Path == wirePath || pkg.Path == "C" || pkg.Path == "unsafe" {
		return fmt.Errorf("interp: reserved package path %q", pkg.Path)
	}
	if !token.IsIdentifier(pkg.Name) || pkg.Name == "_" || pkg.Name == "main" {
		return fmt.Errorf("interp: invalid host package name %q", pkg.Name)
	}
	if _, exists := c.hosts[pkg.Path]; exists {
		return fmt.Errorf("interp: package %q already registered", pkg.Path)
	}
	if len(pkg.Source) == 0 && len(pkg.Funcs) == 0 && len(pkg.Objects) == 0 {
		return fmt.Errorf("interp: empty host package %q", pkg.Path)
	}
	if len(pkg.Source) > 0 {
		file, err := parser.ParseFile(token.NewFileSet(), pkg.Path+"/host.go", pkg.Source, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if file.Name.Name != pkg.Name {
			return fmt.Errorf("interp: %q declares package %s, want %s", pkg.Path, file.Name.Name, pkg.Name)
		}
	}
	pkg.Objects = maps.Clone(pkg.Objects)
	reg := registeredPackage{HostPackage: pkg, calls: make(map[string]hostFunction), browserOnly: len(pkg.Objects) > 0}
	seen := make(map[reflect.Type]bool)
	for name, obj := range pkg.Objects {
		if !token.IsIdentifier(name) || !token.IsExported(name) {
			return fmt.Errorf("interp: invalid object name %q", name)
		}
		if _, ok := pkg.Funcs[name]; ok {
			return fmt.Errorf("interp: duplicate name %s.%s", pkg.Path, name)
		}
		t := obj.Type
		if t == nil || t.Kind() != reflect.Pointer || t.Name() != "" || t.Elem().Kind() != reflect.Struct || t.Elem().Name() == "" {
			return fmt.Errorf("interp: %s.%s: expected a pointer to a named struct", pkg.Path, name)
		}
		if seen[t] {
			return fmt.Errorf("interp: %s: duplicate object type %s", pkg.Path, t)
		}
		seen[t] = true
		for method, fn := range obj.Methods {
			if !token.IsIdentifier(method) || !token.IsExported(method) {
				return fmt.Errorf("interp: invalid method name %q", method)
			}
			if err := reg.add(name+"."+method, fn, t); err != nil {
				return fmt.Errorf("interp: %s.%s.%s: %w", pkg.Path, name, method, err)
			}
		}
		obj.Methods = maps.Clone(obj.Methods)
		pkg.Objects[name] = obj
	}
	for name, fn := range pkg.Funcs {
		if !token.IsIdentifier(name) || !token.IsExported(name) {
			return fmt.Errorf("interp: invalid exported function name %q", name)
		}
		if err := reg.add(name, fn, nil); err != nil {
			return fmt.Errorf("interp: %s.%s: %w", pkg.Path, name, err)
		}
	}
	reg.Source = bytes.Clone(pkg.Source)
	reg.Funcs = maps.Clone(pkg.Funcs)
	if c.hosts == nil {
		c.hosts = make(hostPackages)
	}
	c.hosts[pkg.Path] = reg
	return nil
}

// Resolve method expressions and signatures once, outside the event loop.
func (pkg *registeredPackage) add(name string, f any, receiver reflect.Type) error {
	fn := reflect.ValueOf(f)
	if fn.Kind() != reflect.Func || fn.IsNil() {
		return fmt.Errorf("expected a non-nil function")
	}
	t := fn.Type()
	if receiver != nil && (t.NumIn() == 0 || t.In(0) != receiver) {
		return fmt.Errorf("expected first argument %s", receiver)
	}
	if err := pkg.checkSignature(t, true); err != nil {
		return err
	}
	event := subscription(t)
	pkg.calls[name] = hostFunction{fn, pkg.signature(t), event}
	pkg.browserOnly = pkg.browserOnly || event
	return nil
}

func (pkg HostPackage) checkSignature(t reflect.Type, allowCallback bool) error {
	if t.IsVariadic() || t.Name() != "" {
		return fmt.Errorf("unsupported function signature %s", t)
	}
	for i := 0; i < t.NumIn(); i++ {
		if allowCallback && t.In(i).Kind() == reflect.Func {
			if err := pkg.checkSignature(t.In(i), false); err != nil {
				return fmt.Errorf("callback: %w", err)
			}
			continue
		}
		if !pkg.hostValue(t.In(i)) {
			return fmt.Errorf("unsupported argument %s", t.In(i))
		}
	}
	if allowCallback && subscription(t) {
		return nil
	}
	for i := 0; i < t.NumOut(); i++ {
		if i == t.NumOut()-1 && t.Out(i) == reflect.TypeFor[error]() {
			continue
		}
		if !pkg.hostValue(t.Out(i)) {
			return fmt.Errorf("unsupported result %s", t.Out(i))
		}
	}
	return nil
}

func (pkg HostPackage) hostValue(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		return pkg.objectName(t) != ""
	}
	if t.PkgPath() != "" {
		return false
	}
	switch t.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64, reflect.String:
		return true
	}
	return t == reflect.TypeFor[[]byte]()
}

// A single unsubscribe function distinguishes event registration from a
// synchronous call. Existing bindings never return functions.
func subscription(t reflect.Type) bool {
	if t.NumOut() == 1 && t.Out(0) == reflect.TypeFor[func()]() {
		for i := 0; i < t.NumIn(); i++ {
			if t.In(i).Kind() == reflect.Func {
				return true
			}
		}
	}
	return false
}

func (pkg HostPackage) objectName(t reflect.Type) string {
	for name, obj := range pkg.Objects {
		if obj.Type == t {
			return name
		}
	}
	return ""
}

// Use guest names in the wire signature. Build-time stubs and the live
// host can use different concrete Go types for the same registered object.
func (pkg HostPackage) signature(t reflect.Type) string {
	if len(pkg.Objects) == 0 {
		return t.String()
	}
	return pkg.typeName(t)
}

func (pkg HostPackage) typeName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Pointer:
		return "*" + pkg.objectName(t)
	case reflect.Func:
		in := make([]string, t.NumIn())
		out := make([]string, t.NumOut())
		for i := range in {
			in[i] = pkg.typeName(t.In(i))
		}
		for i := range out {
			out[i] = pkg.typeName(t.Out(i))
		}
		s := "func(" + strings.Join(in, ", ") + ")"
		switch len(out) {
		case 0:
			return s
		case 1:
			return s + " " + out[0]
		}
		return s + " (" + strings.Join(out, ", ") + ")"
	}
	return t.String()
}
