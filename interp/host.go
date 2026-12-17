package interp

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"reflect"

	"golang.org/x/mod/module"
)

// HostPackage makes a package available to scripts by its Go import path.
// Funcs maps exported names to functions in the embedding Go program.
// Source optionally supplies a Go file compiled into the guest package.
// It can define types, methods and helpers that call the registered functions.
type HostPackage struct {
	Path, Name string
	// ImportPath optionally redirects an exact import in the main file
	// to Path. This leaves sibling packages in the original module visible.
	ImportPath string
	Funcs      map[string]any
	Objects    map[string]HostObject
	// Adapt optionally adjusts methods discovered by LinkPackage, after
	// event detection. It receives a function or Async registration and
	// its script name ("Move" or "Item.Move"). Return the original value,
	// an override such as Await(...), or nil to omit the method.
	Adapt func(name string, method any) any
	// Types maps public names to named scalar and interface types on js/wasm.
	Types  map[string]reflect.Type
	Source []byte
}

// HostObject exposes an opaque pointer type to a js/wasm script. Type is
// reflect.TypeFor[*T]() for a named struct T. Methods maps exported names
// to method expressions such as (*T).Move or functions taking *T first.
// RegisterPackage exposes only Methods. LinkPackage also discovers methods
// with supported signatures on Type.
type HostObject struct {
	Type    reflect.Type
	Methods map[string]any
}

const wirePath = "llgo.host/bridge"

type hostPackages map[string]registeredPackage

type registeredPackage struct {
	HostPackage
	calls        map[string]hostFunction
	browserOnly  bool
	wireTypes    map[string]reflect.Type
	declarations map[string]string
	typed        bool
}

type hostFunction struct {
	fn        reflect.Value
	signature string
	event     bool
	mode      callMode
}

// RegisterPackage adds a trusted package to this context. Register before
// compiling or running. Prepared interpreters retain their original bindings.
// Functions accept and return built-in booleans, signed and unsigned integers
// (except uintptr), floats, strings and []byte by value. The last result may
// also be error (message only).
//
// On js/wasm, functions, methods and callbacks also support named scalar
// and interface Types, any, one-dimensional slices and pointers from Objects
// in the same package. The script sees opaque, run-local proxies. Host
// functions and methods can be variadic. Use Async and Await to let script
// event handlers wait for later host notifications.
//
// Callback arguments are synchronous and valid only during the call unless
// the host function or method returns a single func(). This js/wasm form
// subscribes the callbacks until the script calls the returned function or
// RunIR ends. The host's returned function (if non-nil) removes the handlers.
// Keep main alive to receive events. Host bindings and synchronous callbacks
// must return promptly to let the browser deliver later events.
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
	if pkg.ImportPath != "" {
		if err := module.CheckImportPath(pkg.ImportPath); err != nil || pkg.ImportPath == "C" || pkg.ImportPath == "unsafe" || pkg.ImportPath == wirePath {
			return fmt.Errorf("interp: invalid script import %q", pkg.ImportPath)
		}
	}
	for _, other := range c.hosts {
		if (pkg.ImportPath != "" && (pkg.ImportPath == other.ImportPath || pkg.ImportPath == other.Path)) || other.ImportPath == pkg.Path {
			return fmt.Errorf("interp: conflicting script imports for %q and %q", pkg.Path, other.Path)
		}
	}
	if !token.IsIdentifier(pkg.Name) || pkg.Name == "_" || pkg.Name == "main" {
		return fmt.Errorf("interp: invalid host package name %q", pkg.Name)
	}
	if _, exists := c.hosts[pkg.Path]; exists {
		return fmt.Errorf("interp: package %q already registered", pkg.Path)
	}
	if len(pkg.Source) == 0 && len(pkg.Funcs) == 0 && len(pkg.Objects) == 0 && len(pkg.Types) == 0 {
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
	if err := reg.registerTypes(); err != nil {
		return fmt.Errorf("interp: %s: %w", pkg.Path, err)
	}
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
		reg.wireTypes["*"+name] = t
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
	var mode callMode
	if spec, ok := f.(specialFunc); ok {
		f, mode = spec.fn, spec.mode
	}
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
	if mode != "" {
		if err := checkModeSignature(t, mode); err != nil {
			return err
		}
	}
	sig := pkg.signature(t)
	if mode != "" {
		sig = string(mode) + " " + sig
	}
	if needsCodec(t) {
		pkg.typed = true
		sig += pkg.schema(t)
	}
	pkg.calls[name] = hostFunction{fn, sig, event, mode}
	pkg.browserOnly = pkg.browserOnly || event || pkg.typed || t.IsVariadic()
	return nil
}

func (pkg HostPackage) checkSignature(t reflect.Type, allowCallback bool) error {
	if t.Name() != "" || (!allowCallback && t.IsVariadic()) {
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
