package interp

import (
	"fmt"
	"go/token"
	"maps"
	"reflect"
	"strings"
)

// LinkPackage registers a trusted host API by its exported Go method sets.
// Methods of receiver (if non-nil) become package functions. Methods of each
// HostObject become methods on its script proxy, including promoted methods.
// Only signatures supported by RegisterPackage are linked. Explicit Funcs and
// Methods take precedence, e.g. for Await or custom value conversions.
//
// An OnX method ending in a void callback and returning nothing or func() is
// linked as an asynchronous subscription. Even without a host cleanup hook,
// the returned guest unsubscribe function disables future deliveries.
// Use RegisterPackage for an explicit allowlist or synchronous OnX handlers.
// Link the same API when compiling and running a saved image. As with
// RegisterPackage, a browser host must adapt blocking methods using Await.
//
// For example, if service.Lookup returns *Counter, the host can use
//
//	err := ctx.LinkPackage(interp.HostPackage{
//		Path: "example.org/tools", Name: "tools",
//		Objects: map[string]interp.HostObject{
//			"Counter": {Type: reflect.TypeFor[*Counter]()},
//		},
//	}, service)
//
// The script can then import "example.org/tools" and call
// tools.Lookup().Move(1) without a registration for Lookup or Move.
func (c *Context) LinkPackage(pkg HostPackage, receiver any) error {
	if receiver != nil {
		v := reflect.ValueOf(receiver)
		if v.Kind() == reflect.Pointer && v.IsNil() {
			return fmt.Errorf("interp: nil package receiver for %q", pkg.Path)
		}
		pkg.Funcs = pkg.linkMethods("", pkg.Funcs, v.Type(), v)
	}
	pkg.Objects = maps.Clone(pkg.Objects)
	for name, obj := range pkg.Objects {
		if obj.Type != nil && obj.Type.Kind() == reflect.Pointer {
			obj.Methods = pkg.linkMethods(name+".", obj.Methods, obj.Type, reflect.Value{})
			pkg.Objects[name] = obj
		}
	}
	pkg.Adapt = nil
	return c.RegisterPackage(pkg)
}

func (pkg HostPackage) linkMethods(prefix string, explicit map[string]any, typ reflect.Type, receiver reflect.Value) map[string]any {
	methods := make(map[string]any, len(explicit)+typ.NumMethod())
	maps.Copy(methods, explicit)
	for i := 0; i < typ.NumMethod(); i++ {
		method := typ.Method(i)
		if _, ok := methods[method.Name]; ok || !method.IsExported() {
			continue
		}
		fn := method.Func
		if receiver.IsValid() {
			fn = receiver.Method(i)
		}
		t := fn.Type()
		if pkg.checkSignature(t, true) != nil {
			continue
		}
		f := fn.Interface()
		if isEventMethod(method.Name, t) {
			f = Async(eventMethod(fn))
		}
		if pkg.Adapt != nil {
			f = pkg.Adapt(prefix+method.Name, f)
		}
		if f != nil {
			methods[method.Name] = f
		}
	}
	return methods
}

func isEventMethod(name string, t reflect.Type) bool {
	suffix, ok := strings.CutPrefix(name, "On")
	if !ok || (suffix != "" && !token.IsExported(suffix)) || t.NumIn() == 0 {
		return false
	}
	cb := t.In(t.NumIn() - 1)
	return cb.Kind() == reflect.Func && cb.NumOut() == 0 && (t.NumOut() == 0 || subscription(t))
}

// Normalize void registrations to the existing async ABI, so previously
// saved images can use an auto-linked method in place of an explicit adapter.
func eventMethod(fn reflect.Value) any {
	t := fn.Type()
	if t.NumOut() != 0 {
		return fn.Interface()
	}
	in := make([]reflect.Type, t.NumIn())
	for i := range in {
		in[i] = t.In(i)
	}
	cleanup := reflect.TypeFor[func()]()
	reg := reflect.FuncOf(in, []reflect.Type{cleanup}, false)
	return reflect.MakeFunc(reg, func(args []reflect.Value) []reflect.Value {
		fn.Call(args)
		return []reflect.Value{reflect.Zero(cleanup)}
	}).Interface()
}
