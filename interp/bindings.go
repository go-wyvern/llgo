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
		if len(pkg.Funcs) > 0 {
			packages[wirePath] = client
			var b bytes.Buffer
			fmt.Fprintf(&b, "package %s\nimport __llgoHost %q\n", pkg.Name, wirePath)
			for _, name := range slices.Sorted(maps.Keys(pkg.Funcs)) {
				writeStub(&b, path, name, reflect.TypeOf(pkg.Funcs[name]))
			}
			files["bindings.go"] = b.Bytes()
		}
		packages[path] = files
	}
	return packages
}

// Registration restricts all parameter and result types to built-ins, so
// the printed signatures need no extra imports or host type definitions.
func writeStub(b *bytes.Buffer, path, name string, t reflect.Type) {
	fmt.Fprintf(b, "func %s(", name)
	for i := 0; i < t.NumIn(); i++ {
		fmt.Fprintf(b, "a%d %s,", i, t.In(i))
	}
	b.WriteString(") (")
	for i := 0; i < t.NumOut(); i++ {
		fmt.Fprintf(b, "r%d %s,", i, t.Out(i))
	}
	b.WriteString(") {")
	for i := 0; i < t.NumIn(); i++ {
		if t.In(i).Kind() == reflect.Func {
			writeCallback(b, i, t.In(i))
		}
	}
	fmt.Fprintf(b, "__llgoHost.Call(%q,%q,%q,[]any{", path, name, t.String())
	for i := 0; i < t.NumIn(); i++ {
		if t.In(i).Kind() == reflect.Func {
			fmt.Fprintf(b, "cb%d,", i)
		} else {
			fmt.Fprintf(b, "a%d,", i)
		}
	}
	b.WriteString("}")
	for i := 0; i < t.NumOut(); i++ {
		fmt.Fprintf(b, ",&r%d", i)
	}
	b.WriteString("); return }\n")
}

// Generate a typed call in the guest. Only the host needs reflect.MakeFunc.
func writeCallback(b *bytes.Buffer, index int, t reflect.Type) {
	fmt.Fprintf(b, "var cb%[1]d __llgoHost.Callback; if a%[1]d!=nil {cb%[1]d=func(in,out *__llgoHost.Message){", index)
	for i := 0; i < t.NumIn(); i++ {
		fmt.Fprintf(b, "var p%d %s; in.Get(&p%d);", i, t.In(i), i)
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
		fmt.Fprintf(b, "p%d,", i)
	}
	b.WriteString(");")
	for i := 0; i < t.NumOut(); i++ {
		if t.Out(i) == reflect.TypeFor[error]() {
			fmt.Fprintf(b, "out.Put(&v%d);", i)
		} else {
			fmt.Fprintf(b, "out.Put(v%d);", i)
		}
	}
	b.WriteString("}};")
}
