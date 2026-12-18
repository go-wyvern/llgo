//go:build llgo && js && wasm && llgo.lli

package interp

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"unsafe"

	"github.com/xgo-dev/llgo/interp/internal/lliclass"
	"github.com/xgo-dev/llgo/interp/internal/llitext"
)

// Each reflected host object owns an interpreter slot array. A copied object
// receives its own slots on its first method call, with pointer fields rebound
// to the actual objects selected by the host.
type lliClasses struct {
	*lliSession
	specs         map[string]llitext.Class
	types         map[string]reflect.Type
	objectsByAddr map[uint64]reflect.Value
}

func (s *lliSession) installClasses() {
	c := &lliClasses{lliSession: s, specs: make(map[string]llitext.Class), objectsByAddr: make(map[uint64]reflect.Value)}
	s.classes = c.invokeClass
	dispose := s.dispose
	s.dispose = func() { lliclass.Reset(); dispose() }
}

func (c *lliClasses) define(input string) {
	var specs []llitext.Class
	if err := json.Unmarshal([]byte(input), &specs); err != nil {
		panic(err)
	}
	var decls []lliclass.Class
	for _, spec := range specs {
		base, ok := lliTypes.Load(spec.Base)
		if !ok {
			panic("unregistered embedded type " + spec.Base)
		}
		d := lliclass.Class{Name: spec.Name, Base: base.(reflect.Type), Methods: spec.Methods}
		for _, f := range spec.Fields {
			field := lliclass.Field{Name: f.Name, PointerTo: f.PointerTo, Anonymous: f.Anonymous}
			if f.Host != "" {
				switch f.Host {
				case "int":
					field.Type = reflect.TypeFor[int]()
				case "int64":
					field.Type = reflect.TypeFor[int64]()
				case "uint":
					field.Type = reflect.TypeFor[uint]()
				case "uint64":
					field.Type = reflect.TypeFor[uint64]()
				case "float64":
					field.Type = reflect.TypeFor[float64]()
				case "string":
					field.Type = reflect.TypeFor[string]()
				default:
					v, ok := lliTypes.Load(f.Host)
					if !ok {
						panic("missing field type " + f.Host)
					}
					field.Type = v.(reflect.Type)
				}
			}
			d.Fields = append(d.Fields, field)
		}
		d.Fields = append(d.Fields, lliclass.Field{Name: "LLGoAddress", Type: reflect.TypeFor[uint64]()})
		decls = append(decls, d)
		c.specs[d.Name] = spec
	}
	var err error
	c.types, err = lliclass.Define(decls, c.dispatch)
	if err != nil {
		panic(err)
	}
}

func (c *lliClasses) invokeClass(op string, w [4]uint64) uint64 {
	if op == "llgo.classes" {
		c.define(c.object(w[0]).String())
		return 0
	}
	addr := w[0]
	slots := c.slots[addr]
	if op == "llgo.set" {
		obj := c.objectsByAddr[addr].Elem()
		for i, f := range c.specs[obj.Type().Name()].Fields {
			if uint64(f.Slot) == w[1] {
				dst := lliWritable(obj.Field(i + 1))
				dst.Set(c.decode(dst.Type(), w[2]))
				if dst.Kind() == reflect.Struct {
					slots[f.Slot] = c.hold(dst)
				}
				return 0
			}
		}
		panic("invalid script field")
	}
	if base, ok := strings.CutPrefix(op, "llgo.new."); ok {
		name := c.object(w[1]).String()
		spec := c.specs[name]
		if base != spec.Base || len(slots) != spec.Words || len(slots) == 0 {
			panic("invalid class layout " + name)
		}
		obj := reflect.New(c.types[name])
		c.objectsByAddr[addr] = obj
		obj.Elem().Field(1 + len(spec.Fields)).SetUint(addr)
		c.bindFields(obj.Elem(), slots)
		return c.hold(obj.Elem().Field(0).Addr())
	}
	name := strings.TrimPrefix(op, "llgo.interface.")
	obj := c.objectsByAddr[addr]
	if !obj.IsValid() || obj.Elem().Type() != c.types[name] || slots[0] != w[1] {
		panic("invalid class receiver " + name)
	}
	for i, f := range c.specs[name].Fields {
		if f.PointerTo == "" {
			continue
		}
		dst := lliWritable(obj.Elem().Field(i + 1))
		if target := slots[f.Slot]; target == 0 {
			dst.SetZero()
		} else {
			dst.Set(c.objectsByAddr[target])
		}
	}
	return c.hold(obj)
}

// Unexported script fields belong to the interpreted package.
func lliWritable(v reflect.Value) reflect.Value {
	if v.CanSet() {
		return v
	}
	return reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem()
}

func (c *lliClasses) address(obj reflect.Value) uint64 {
	if obj.IsNil() {
		return 0
	}
	v := obj.Elem()
	spec := c.specs[v.Type().Name()]
	field := v.Field(len(spec.Fields) + 1)
	addr := field.Uint()
	if orig := c.objectsByAddr[addr]; orig.IsValid() && orig.Pointer() == obj.Pointer() {
		return addr
	}
	next := c.alloc(uint64(spec.Words))
	copy(c.slots[next], c.slots[addr])
	c.objectsByAddr[next] = obj
	field.SetUint(next)
	c.slots[next][0] = c.hold(v.Field(0).Addr())
	c.bindFields(v, c.slots[next])
	return next
}

func (c *lliClasses) dispatch(obj reflect.Value, method string) {
	if !c.enter() {
		return
	}
	defer c.leave()
	if c.err != nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			c.err = fmt.Errorf("interp: LLI method %s: %v", method, r)
		}
	}()
	name := obj.Elem().Type().Name()
	addr := c.address(obj)
	for i, f := range c.specs[name].Fields {
		if f.PointerTo == "" {
			continue
		}
		c.slots[addr][f.Slot] = c.address(lliWritable(obj.Elem().Field(i + 1)))
	}
	if _, err := c.callback("main."+name+"."+method, &[6]uint64{addr}); err != nil {
		c.err = err
	}
}

func (c *lliClasses) bindFields(v reflect.Value, slots lliVector) {
	for i, f := range c.specs[v.Type().Name()].Fields {
		if f.PointerTo != "" {
			continue
		}
		dst := lliWritable(v.Field(i + 1))
		switch dst.Kind() {
		case reflect.String, reflect.Struct:
			slots[f.Slot] = c.hold(dst)
		default:
			if dst.Type().Size() != 8 {
				panic("expected a word-sized field " + f.Name)
			}
			slots[f.Slot] = uint64(dst.UnsafeAddr())
		}
	}
}
