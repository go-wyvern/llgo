package interp

import (
	"fmt"
	"math"
	"reflect"
	"sync"
	"sync/atomic"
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
	objects  []reflect.Value
	running  atomic.Int32 // active interpreter stacks, -1 once closed
	drain    atomic.Bool
	dispose  func()
	callback func(string, *[6]uint64) (uint64, error)
	err      error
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
	case reflect.Func:
		if word != 0 {
			closure := s.object(word).Interface().(lliClosure)
			return s.makeCallback(t, closure)
		}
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

type lliClosure struct {
	name     string
	captures [4]uint64
}

func (s *lliSession) enter() bool {
	for {
		n := s.running.Load()
		if n < 0 || s.drain.Load() {
			return false
		}
		if s.running.CompareAndSwap(n, n+1) {
			return true
		}
	}
}

func (s *lliSession) leave() {
	if s.running.Add(-1) == 0 && s.drain.Load() {
		s.close()
	}
}

func (s *lliSession) close() bool {
	if s.running.CompareAndSwap(0, -1) {
		s.objects = nil
		if s.dispose != nil {
			s.dispose()
		}
	}
	return s.running.Load() < 0
}

// A subscription may outlive the guest. Drop late calls without entering a
// closed or replaced interpreter.
func (s *lliSession) makeCallback(t reflect.Type, closure lliClosure) reflect.Value {
	if t.IsVariadic() || t.NumIn() > 2 || t.NumOut() > 1 {
		panic(fmt.Sprintf("unsupported LLI callback %v", t))
	}
	return reflect.MakeFunc(t, func(in []reflect.Value) (out []reflect.Value) {
		if t.NumOut() == 1 {
			out = []reflect.Value{reflect.Zero(t.Out(0))}
		}
		if !s.enter() {
			return out
		}
		defer s.leave()
		if s.err != nil {
			return out
		}
		defer func() {
			if r := recover(); r != nil {
				s.err = fmt.Errorf("interp: LLI callback %q: %v", closure.name, r)
			}
		}()
		var words [6]uint64
		copy(words[:4], closure.captures[:])
		for i, v := range in {
			words[i+4] = s.encode(v)
		}
		value, err := s.callback(closure.name, &words)
		if err != nil {
			s.err = err
		}
		if len(out) > 0 && s.err == nil {
			out[0] = s.decode(t.Out(0), value)
		}
		return out
	})
}
