package interp

import (
	"crypto/sha256"
	"fmt"
	"go/token"
	"maps"
	"reflect"
	"strings"
)

func (pkg HostPackage) hostValue(t reflect.Type) bool {
	if t.Kind() == reflect.Slice {
		if t.Name() != "" || t.Elem().Kind() == reflect.Slice {
			return false
		}
		t = t.Elem()
	}
	if t.Kind() == reflect.Pointer {
		return pkg.objectName(t) != ""
	}
	if t.PkgPath() != "" {
		return pkg.registeredName(t) != ""
	}
	return scalar(t) || t == reflect.TypeFor[any]()
}

func scalar(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64, reflect.String:
		return true
	}
	return false
}

// Keep the original fast path for plain values and object handles.
func needsCodec(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Func:
		for i := 0; i < t.NumIn(); i++ {
			if needsCodec(t.In(i)) {
				return true
			}
		}
		for i := 0; i < t.NumOut(); i++ {
			if needsCodec(t.Out(i)) {
				return true
			}
		}
		return false
	case reflect.Slice:
		return t != reflect.TypeFor[[]byte]()
	case reflect.Interface:
		return t != reflect.TypeFor[error]()
	}
	return t.PkgPath() != ""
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
	if len(pkg.Objects) == 0 && !needsCodec(t) {
		return t.String()
	}
	return pkg.typeName(t)
}

func (pkg HostPackage) typeName(t reflect.Type) string {
	if t == reflect.TypeFor[any]() {
		return "any"
	}
	if name := pkg.registeredName(t); name != "" {
		return name
	}
	switch t.Kind() {
	case reflect.Slice:
		return "[]" + pkg.typeName(t.Elem())
	case reflect.Pointer:
		return "*" + pkg.objectName(t)
	case reflect.Func:
		in := make([]string, t.NumIn())
		out := make([]string, t.NumOut())
		for i := range in {
			in[i] = pkg.paramName(t, i)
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

func (pkg HostPackage) paramName(t reflect.Type, i int) string {
	if t.IsVariadic() && i == t.NumIn()-1 {
		return "..." + pkg.typeName(t.In(i).Elem())
	}
	return pkg.typeName(t.In(i))
}

func (pkg HostPackage) registeredName(t reflect.Type) string {
	for name, typ := range pkg.Types {
		if typ == t {
			return name
		}
	}
	return ""
}

// The declaration is shared by guest source generation and the signature
// check. A build and its player must agree on scalar widths and methods.
func (pkg *registeredPackage) registerTypes() error {
	pkg.Types = maps.Clone(pkg.Types)
	pkg.wireTypes = make(map[string]reflect.Type)
	seen := make(map[reflect.Type]bool)
	pkg.declarations = make(map[string]string)
	for name, t := range pkg.Types {
		var decl strings.Builder
		if !token.IsIdentifier(name) || !token.IsExported(name) || t == nil || t.PkgPath() == "" || t.Name() == "" {
			return fmt.Errorf("invalid named type %q", name)
		}
		_, fn := pkg.Funcs[name]
		_, obj := pkg.Objects[name]
		if fn || obj || seen[t] {
			return fmt.Errorf("duplicate host type or name %q", name)
		}
		seen[t] = true
		pkg.wireTypes[name] = t
		fmt.Fprintf(&decl, "type %s ", name)
		switch {
		case scalar(t):
			fmt.Fprintln(&decl, t.Kind().String())
		case t.Kind() == reflect.Interface && t.NumMethod() > 0:
			decl.WriteString("interface {\n")
			for i := 0; i < t.NumMethod(); i++ {
				m := t.Method(i)
				if !token.IsExported(m.Name) {
					return fmt.Errorf("unexported interface method %s.%s", name, m.Name)
				}
				if err := pkg.checkSignature(m.Type, true); err != nil {
					return fmt.Errorf("%s.%s: %w", name, m.Name, err)
				}
				fmt.Fprintln(&decl, m.Name+strings.TrimPrefix(pkg.typeName(m.Type), "func"))
			}
			decl.WriteString("}\n")
		default:
			return fmt.Errorf("unsupported named type %s", t)
		}
		pkg.declarations[name] = decl.String()
	}
	pkg.browserOnly = pkg.browserOnly || len(pkg.Types) > 0
	return nil
}

// Fingerprint only the named types reachable from this signature. Adding
// an unrelated binding to the host should not invalidate a saved image.
func (pkg registeredPackage) schema(t reflect.Type) string {
	if len(pkg.Types) == 0 {
		return ""
	}
	var definitions strings.Builder
	seen := make(map[reflect.Type]bool)
	var visit func(reflect.Type)
	visit = func(t reflect.Type) {
		switch t.Kind() {
		case reflect.Func:
			for i := 0; i < t.NumIn(); i++ {
				visit(t.In(i))
			}
			for i := 0; i < t.NumOut(); i++ {
				visit(t.Out(i))
			}
		case reflect.Slice:
			visit(t.Elem())
		default:
			if t.PkgPath() == "" || seen[t] {
				return
			}
			seen[t] = true
			definitions.WriteString(pkg.declarations[pkg.registeredName(t)])
			if t.Kind() == reflect.Interface {
				for i := 0; i < t.NumMethod(); i++ {
					visit(t.Method(i).Type)
				}
			}
		}
	}
	visit(t)
	if definitions.Len() == 0 {
		return ""
	}
	return fmt.Sprintf(" #%x", sha256.Sum256([]byte(definitions.String())))
}
