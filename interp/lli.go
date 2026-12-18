package interp

import (
	"fmt"
	"math"
	"reflect"
	"sync"
)

var lliFunctions sync.Map

// RegisterLLIFunc publishes an exported Go function to trusted LLI programs.
// Generate these calls at host build time with chore/llihost.
func RegisterLLIFunc(name string, fn any) {
	v := reflect.ValueOf(fn)
	if name == "" || v.Kind() != reflect.Func || v.IsNil() {
		panic("interp: invalid LLI function " + name)
	}
	if _, dup := lliFunctions.LoadOrStore(name, v); dup {
		panic("interp: duplicate LLI function " + name)
	}
}

// The LLVM interpreter only sees scalar words. Keep objects in scanned Go
// storage for this session, including while a host method triggers GC.
type lliSession struct {
	objects []reflect.Value
	err     error
}

func (s *lliSession) hold(v reflect.Value) uint64 {
	s.objects = append(s.objects, v)
	return uint64(len(s.objects))
}
func (s *lliSession) object(id uint64) reflect.Value {
	if id == 0 || id > uint64(len(s.objects)) {
		panic(fmt.Sprintf("invalid host handle %d", id))
	}
	return s.objects[id-1]
}
func (s *lliSession) decode(t reflect.Type, word uint64) reflect.Value {
	v := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(int64(word))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		v.SetUint(word)
	case reflect.Bool:
		v.SetBool(word != 0)
	case reflect.Float64:
		v.SetFloat(math.Float64frombits(word))
	case reflect.String, reflect.Pointer, reflect.Struct, reflect.Slice, reflect.Interface:
		if word != 0 {
			v.Set(s.object(word))
		}
	default:
		panic(fmt.Sprintf("unsupported LLI argument %v", t))
	}
	return v
}
func (s *lliSession) encode(v reflect.Value) uint64 {
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return uint64(v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint()
	case reflect.Bool:
		if v.Bool() {
			return 1
		}
		return 0
	case reflect.Float64:
		return math.Float64bits(v.Float())
	case reflect.Pointer, reflect.Slice, reflect.Interface:
		if v.IsNil() {
			return 0
		}
	case reflect.String, reflect.Struct:
	default:
		panic(fmt.Sprintf("unsupported LLI result %v", v.Type()))
	}
	return s.hold(v)
}

func (s *lliSession) invoke(name string, receiver uint64, words [4]uint64) (result uint64) {
	if s.err != nil {
		return 0
	}
	defer func() {
		if v := recover(); v != nil {
			s.err = fmt.Errorf("interp: LLI call %q: %v", name, v)
		}
	}()
	var fn reflect.Value
	if receiver == 0 {
		if v, ok := lliFunctions.Load(name); ok {
			fn = v.(reflect.Value)
		}
	} else {
		fn = s.object(receiver).MethodByName(name)
	}
	if !fn.IsValid() {
		s.err = fmt.Errorf("interp: unknown LLI symbol %q", name)
		return 0
	}
	typ := fn.Type()
	if typ.IsVariadic() || typ.NumIn() > len(words) || typ.NumOut() > 1 {
		s.err = fmt.Errorf("interp: unsupported LLI signature for %s: %v", name, typ)
		return 0
	}
	args := make([]reflect.Value, typ.NumIn())
	for i := range args {
		args[i] = s.decode(typ.In(i), words[i])
	}
	if values := fn.Call(args); len(values) > 0 {
		return s.encode(values[0])
	}
	return 0
}
