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

//go:embed internal/hostwire/value.go
var jsValues []byte

//go:embed internal/hostwire/message_js.go
var jsMessage []byte

func (c *Context) compileJSIR(pkg *Package) ([]byte, error) {
	src, err := c.hosts.linkImports(pkg.source)
	if err != nil {
		return nil, err
	}
	if c.Bootstrap != "" {
		src, err = wrapMain(src, c.Bootstrap)
		if err != nil {
			return nil, err
		}
	}
	packages := c.hosts.sources(map[string][]byte{"message.go": protocol, "client_js.go": jsClient, "message_js.go": jsMessage, "value.go": jsValues})
	wasm, factory, err := build.BuildJSImage(c.Dir, filepath.Base(pkg.filename), src, build.JSImageOptions{Packages: packages, Optimize: c.OptimizeWasm})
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
		if len(pkg.calls) > 0 || len(pkg.Objects) > 0 || len(pkg.Types) > 0 {
			var b bytes.Buffer
			fmt.Fprintf(&b, "package %s\n", pkg.Name)
			if len(pkg.calls) > 0 {
				packages[wirePath] = client
				fmt.Fprintf(&b, "import __llgoHost %q\n", wirePath)
			}
			if pkg.typed {
				b.WriteString("import __llgoReflect \"reflect\"\n")
			}
			if len(pkg.Objects) > 0 {
				b.WriteString("import __llgoSync \"sync\"\nvar __llgoMu __llgoSync.Mutex\n")
			}
			for _, name := range slices.Sorted(maps.Keys(pkg.declarations)) {
				b.WriteString(pkg.declarations[name])
			}
			if pkg.typed {
				pkg.writeCodec(&b)
			}
			for _, receiver := range slices.Sorted(maps.Keys(pkg.Objects)) {
				writeProxy(&b, receiver)
				methods := pkg.Objects[receiver].Methods
				for _, name := range slices.Sorted(maps.Keys(methods)) {
					pkg.writeStub(&b, receiver, name)
				}
			}
			for _, name := range slices.Sorted(maps.Keys(pkg.Funcs)) {
				pkg.writeStub(&b, "", name)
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

// Dynamic interface values name guest types. Only the generated proxy
// functions know how to intern a handle in this package.
func (pkg registeredPackage) writeCodec(b *bytes.Buffer) {
	b.WriteString("var __llgoCodec=__llgoHost.Codec{Types:map[string]__llgoReflect.Type{")
	for _, name := range slices.Sorted(maps.Keys(pkg.wireTypes)) {
		fmt.Fprintf(b, "%q:__llgoReflect.TypeFor[%s](),", name, name)
	}
	b.WriteString("},")
	if len(pkg.Objects) > 0 {
		b.WriteString("Handle:func(p any)uint64{return p.(interface{__llgoHandle()uint64}).__llgoHandle()},")
		b.WriteString("Object:func(t __llgoReflect.Type,id uint64)any{switch t{")
		for _, name := range slices.Sorted(maps.Keys(pkg.Objects)) {
			fmt.Fprintf(b, "case __llgoReflect.TypeFor[*%s]():return __llgoProxy%s(id);", name, name)
		}
		b.WriteString("};panic(\"unknown host object\")},")
	}
	b.WriteString("}\n")
}

// A method expression's first parameter becomes the guest receiver. It
// still occupies argument zero in the message and in callback indexes.
func (pkg registeredPackage) writeStub(b *bytes.Buffer, receiver, name string) {
	first, key := 0, name
	b.WriteString("func ")
	if receiver != "" {
		fmt.Fprintf(b, "(a0 *%s) ", receiver)
		first, key = 1, receiver+"."+name
	}
	binding := pkg.calls[key]
	t := binding.fn.Type()
	n := t.NumIn()
	if binding.mode == awaitCall {
		n--
	}
	fmt.Fprintf(b, "%s(", name)
	for i := first; i < n; i++ {
		fmt.Fprintf(b, "a%d %s,", i, pkg.paramName(t, i))
	}
	b.WriteString(") (")
	if binding.mode == awaitCall {
		pkg.writeWait(b, n, t.In(n))
	} else {
		for i := 0; i < t.NumOut(); i++ {
			fmt.Fprintf(b, "r%d %s,", i, pkg.typeName(t.Out(i)))
		}
		b.WriteString(") {")
	}
	for i := 0; i < t.NumIn(); i++ {
		if t.In(i).Kind() == reflect.Func {
			pkg.writeCallback(b, i, t.In(i), binding.mode == asyncEvent && t.In(i).NumOut() == 0)
		}
	}
	for i := 0; i < t.NumOut(); i++ {
		if t.Out(i).Kind() == reflect.Pointer {
			fmt.Fprintf(b, "var h%d uint64;", i)
		}
	}
	if binding.mode == awaitCall {
		b.WriteString("off:=__llgoHost.Subscribe(")
	} else if binding.event {
		b.WriteString("return __llgoHost.Subscribe(")
	} else {
		b.WriteString("__llgoHost.Call(")
	}
	fmt.Fprintf(b, "%q,%q,%q,[]any{", pkg.Path, key, binding.signature)
	for i := 0; i < t.NumIn(); i++ {
		switch {
		case t.In(i).Kind() == reflect.Func:
			fmt.Fprintf(b, "cb%d,", i)
		case t.In(i).Kind() == reflect.Pointer:
			fmt.Fprintf(b, "a%d.__llgoHandle(),", i)
		case needsCodec(t.In(i)):
			fmt.Fprintf(b, "__llgoCodec.Value(&a%d),", i)
		default:
			fmt.Fprintf(b, "a%d,", i)
		}
	}
	b.WriteString("}")
	if binding.mode == awaitCall {
		b.WriteString(");defer off();v:=<-done;_ = v;")
		for i := 0; i < t.In(n).NumIn(); i++ {
			fmt.Fprintf(b, "r%d=v.f%d;", i, i)
		}
		b.WriteString("return }\n")
		return
	}
	if binding.event {
		b.WriteString(") }\n")
		return
	}
	for i := 0; i < t.NumOut(); i++ {
		if t.Out(i).Kind() == reflect.Pointer {
			fmt.Fprintf(b, ",&h%d", i)
		} else if needsCodec(t.Out(i)) {
			fmt.Fprintf(b, ",__llgoCodec.Value(&r%d)", i)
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

// A buffered channel also accepts inline completion during registration.
// A duplicate notification must never block a JS callback.
func (pkg HostPackage) writeWait(b *bytes.Buffer, index int, cb reflect.Type) {
	for i := 0; i < cb.NumIn(); i++ {
		fmt.Fprintf(b, "r%d %s,", i, pkg.typeName(cb.In(i)))
	}
	b.WriteString("){__llgoHost.CheckWait();type result struct{")
	for i := 0; i < cb.NumIn(); i++ {
		fmt.Fprintf(b, "f%d %s;", i, pkg.typeName(cb.In(i)))
	}
	fmt.Fprintf(b, "};done:=make(chan result,1);a%d:=func(", index)
	for i := 0; i < cb.NumIn(); i++ {
		fmt.Fprintf(b, "v%d %s,", i, pkg.typeName(cb.In(i)))
	}
	b.WriteString("){select{case done<-result{")
	for i := 0; i < cb.NumIn(); i++ {
		fmt.Fprintf(b, "v%d,", i)
	}
	b.WriteString("}:default:}};")
}

// Generate a typed call in the guest. Only the host needs reflect.MakeFunc.
func (pkg HostPackage) writeCallback(b *bytes.Buffer, index int, t reflect.Type, async bool) {
	fmt.Fprintf(b, "var cb%[1]d __llgoHost.Callback; if a%[1]d!=nil {cb%[1]d=func(in,out *__llgoHost.Message){", index)
	for i := 0; i < t.NumIn(); i++ {
		name := pkg.typeName(t.In(i))
		if t.In(i).Kind() == reflect.Pointer {
			name = "uint64"
		}
		fmt.Fprintf(b, "var p%d %s;", i, name)
		if needsCodec(t.In(i)) {
			fmt.Fprintf(b, "__llgoCodec.Value(&p%d).ReadFromMessage(in);", i)
		} else {
			fmt.Fprintf(b, "in.Get(&p%d);", i)
		}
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
	if async {
		b.WriteString("go func(){defer __llgoHost.RecoverEvent();")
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
	if async {
		b.WriteString("}();")
	}
	for i := 0; i < t.NumOut(); i++ {
		switch {
		case needsCodec(t.Out(i)):
			fmt.Fprintf(b, "__llgoCodec.Value(&v%d).WriteToMessage(out);", i)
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
