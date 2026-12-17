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
	Funcs      map[string]any
	Source     []byte
}

const wirePath = "llgo.host/bridge"

type hostPackages map[string]HostPackage

// RegisterPackage adds a trusted package to this context. Register before
// compiling or running. Prepared interpreters retain their original bindings.
// Functions accept and return built-in booleans, signed and unsigned integers
// (except uintptr), floats, strings and []byte by value. The last result may
// also be error (message only).
// A function argument may be a synchronous script callback with the same
// value types. Invoke it only during the call, without retaining it.
// Host functions should return promptly on their own.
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
	if len(pkg.Source) == 0 && len(pkg.Funcs) == 0 {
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
	for name, fn := range pkg.Funcs {
		if !token.IsIdentifier(name) || !token.IsExported(name) {
			return fmt.Errorf("interp: invalid exported function name %q", name)
		}
		if err := checkHostFunc(reflect.ValueOf(fn)); err != nil {
			return fmt.Errorf("interp: %s.%s: %w", pkg.Path, name, err)
		}
	}
	pkg.Source = bytes.Clone(pkg.Source)
	pkg.Funcs = maps.Clone(pkg.Funcs)
	if c.hosts == nil {
		c.hosts = make(hostPackages)
	}
	c.hosts[pkg.Path] = pkg
	return nil
}

func checkHostFunc(fn reflect.Value) error {
	if fn.Kind() != reflect.Func || fn.IsNil() {
		return fmt.Errorf("expected a non-nil function")
	}
	return checkSignature(fn.Type(), true)
}

func checkSignature(t reflect.Type, allowCallback bool) error {
	if t.IsVariadic() || t.Name() != "" {
		return fmt.Errorf("unsupported function signature %s", t)
	}
	for i := 0; i < t.NumIn(); i++ {
		if allowCallback && t.In(i).Kind() == reflect.Func {
			if err := checkSignature(t.In(i), false); err != nil {
				return fmt.Errorf("callback: %w", err)
			}
			continue
		}
		if !hostValue(t.In(i)) {
			return fmt.Errorf("unsupported argument %s", t.In(i))
		}
	}
	for i := 0; i < t.NumOut(); i++ {
		if i == t.NumOut()-1 && t.Out(i) == reflect.TypeFor[error]() {
			continue
		}
		if !hostValue(t.Out(i)) {
			return fmt.Errorf("unsupported result %s", t.Out(i))
		}
	}
	return nil
}

func hostValue(t reflect.Type) bool {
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
