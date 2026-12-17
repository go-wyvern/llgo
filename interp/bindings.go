//go:build cgo && !ios && !llgo && (darwin || linux || windows)

package interp

import (
	"bytes"
	_ "embed"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/xgo-dev/llgo/internal/build"
	"github.com/xgo-dev/llgo/interp/internal/jsimage"
)

//go:embed internal/hostwire/client_js.go
var jsClient []byte

//go:embed internal/hostwire/message_js.go
var jsMessage []byte

func (c *Context) compileJSIR(pkg *Package) ([]byte, error) {
	packages := c.hosts.sources(map[string][]byte{"message.go": protocol, "client_js.go": jsClient, "message_js.go": jsMessage})
	wasm, factory, err := build.BuildJSImage(c.Dir, filepath.Base(pkg.filename), pkg.source, packages)
	if err != nil {
		return nil, err
	}
	return jsimage.Encode(wasm, factory)
}

// Compile the same framing code on both sides, without requiring the script's
// module to depend on LLGo or the host application's sources.
//
//go:embed internal/hostwire/message.go
var protocol []byte

func (h hostPackages) sources(client map[string][]byte) map[string]map[string][]byte {
	if len(h) == 0 {
		return nil
	}
	packages := make(map[string]map[string][]byte)
	for path, pkg := range h {
		files := make(map[string][]byte)
		if len(pkg.Source) != 0 {
			files["host.go"] = pkg.Source
		}
		if len(pkg.Funcs) > 0 || len(pkg.Objects) > 0 {
			var b bytes.Buffer
			fmt.Fprintf(&b, "package %s\n", pkg.Name)
			if len(pkg.calls) > 0 {
				packages[wirePath] = client
				fmt.Fprintf(&b, "import __llgoHost %q\n", wirePath)
			}
			if len(pkg.Objects) > 0 {
				b.WriteString("import __llgoSync \"sync\"\nvar __llgoMu __llgoSync.Mutex\n")
			}
			for _, receiver := range slices.Sorted(maps.Keys(pkg.Objects)) {
				writeProxy(&b, receiver)
				methods := pkg.Objects[receiver].Methods
				for _, name := range slices.Sorted(maps.Keys(methods)) {
					pkg.writeStub(&b, receiver, name, reflect.TypeOf(methods[name]))
				}
			}
			for _, name := range slices.Sorted(maps.Keys(pkg.Funcs)) {
				pkg.writeStub(&b, "", name, reflect.TypeOf(pkg.Funcs[name]))
			}
			files["bindings.go"] = b.Bytes()
		}
		packages[path] = files
	}
	return packages
}

// Intern each handle in the guest so pointers received through calls and
// events compare equal. A zero handle represents nil in both directions.
func writeProxy(b *bytes.Buffer, name string) {
	fmt.Fprintf(b, `
type %[1]s struct { __llgoID uint64 }
var __llgoRefs%[1]s = make(map[uint64]*%[1]s)
func __llgoProxy%[1]s(id uint64) *%[1]s {
	if id == 0 { return nil }
	__llgoMu.Lock()
	defer __llgoMu.Unlock()
	p := __llgoRefs%[1]s[id]
	if p == nil {
		p = &%[1]s{__llgoID:id}
		__llgoRefs%[1]s[id] = p
	}
	return p
}
func (p *%[1]s) __llgoHandle() uint64 {
	if p == nil { return 0 }
	if p.__llgoID == 0 { panic("interp: uninitialized %[1]s host object") }
	return p.__llgoID
}
`, name)
}

// A method expression's first parameter becomes the guest receiver. It
// still occupies argument zero in the message and in callback indexes.
func (pkg HostPackage) writeStub(b *bytes.Buffer, receiver, name string, t reflect.Type) {
	first, key := 0, name
	b.WriteString("func ")
	if receiver != "" {
		fmt.Fprintf(b, "(a0 *%s) ", receiver)
		first, key = 1, receiver+"."+name
	}
	fmt.Fprintf(b, "%s(", name)
	for i := first; i < t.NumIn(); i++ {
		fmt.Fprintf(b, "a%d %s,", i, pkg.typeName(t.In(i)))
	}
	b.WriteString(") (")
	for i := 0; i < t.NumOut(); i++ {
		fmt.Fprintf(b, "r%d %s,", i, pkg.typeName(t.Out(i)))
	}
	b.WriteString(") {")
	for i := 0; i < t.NumIn(); i++ {
		if t.In(i).Kind() == reflect.Func {
			pkg.writeCallback(b, i, t.In(i))
		}
	}
	for i := 0; i < t.NumOut(); i++ {
		if t.Out(i).Kind() == reflect.Pointer {
			fmt.Fprintf(b, "var h%d uint64;", i)
		}
	}
	event := subscription(t)
	if event {
		b.WriteString("return __llgoHost.Subscribe(")
	} else {
		b.WriteString("__llgoHost.Call(")
	}
	fmt.Fprintf(b, "%q,%q,%q,[]any{", pkg.Path, key, pkg.signature(t))
	for i := 0; i < t.NumIn(); i++ {
		switch t.In(i).Kind() {
		case reflect.Func:
			fmt.Fprintf(b, "cb%d,", i)
		case reflect.Pointer:
			fmt.Fprintf(b, "a%d.__llgoHandle(),", i)
		default:
			fmt.Fprintf(b, "a%d,", i)
		}
	}
	b.WriteString("}")
	if event {
		b.WriteString(") }\n")
		return
	}
	for i := 0; i < t.NumOut(); i++ {
		if t.Out(i).Kind() == reflect.Pointer {
			fmt.Fprintf(b, ",&h%d", i)
		} else {
			fmt.Fprintf(b, ",&r%d", i)
		}
	}
	b.WriteString(");")
	for i := 0; i < t.NumOut(); i++ {
		if name := pkg.objectName(t.Out(i)); name != "" {
			fmt.Fprintf(b, "r%d=__llgoProxy%s(h%d);", i, name, i)
		}
	}
	b.WriteString("return }\n")
}

// Generate a typed call in the guest. Only the host needs reflect.MakeFunc.
func (pkg HostPackage) writeCallback(b *bytes.Buffer, index int, t reflect.Type) {
	fmt.Fprintf(b, "var cb%[1]d __llgoHost.Callback; if a%[1]d!=nil {cb%[1]d=func(in,out *__llgoHost.Message){", index)
	for i := 0; i < t.NumIn(); i++ {
		name := pkg.typeName(t.In(i))
		if t.In(i).Kind() == reflect.Pointer {
			name = "uint64"
		}
		fmt.Fprintf(b, "var p%d %s; in.Get(&p%d);", i, name, i)
	}
	for i := 0; i < t.NumOut(); i++ {
		if i != 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(b, "v%d", i)
	}
	if t.NumOut() > 0 {
		b.WriteString(":=")
	}
	fmt.Fprintf(b, "a%d(", index)
	for i := 0; i < t.NumIn(); i++ {
		if name := pkg.objectName(t.In(i)); name != "" {
			fmt.Fprintf(b, "__llgoProxy%s(p%d),", name, i)
		} else {
			fmt.Fprintf(b, "p%d,", i)
		}
	}
	b.WriteString(");")
	for i := 0; i < t.NumOut(); i++ {
		switch {
		case t.Out(i) == reflect.TypeFor[error]():
			fmt.Fprintf(b, "out.Put(&v%d);", i)
		case t.Out(i).Kind() == reflect.Pointer:
			fmt.Fprintf(b, "out.Put(v%d.__llgoHandle());", i)
		default:
			fmt.Fprintf(b, "out.Put(v%d);", i)
		}
	}
	b.WriteString("}};")
}
