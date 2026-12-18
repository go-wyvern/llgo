package interp

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
)

var lliFunctions sync.Map
var lliTypes sync.Map
var errLLIBusy = errors.New("interp: LLI is busy")

// RegisterLLIType exposes a named host struct for embedding by interpreted
// code. The sample must be a pointer to the type and may be nil.
func RegisterLLIType(name string, sample any) {
	t := reflect.TypeOf(sample)
	if name == "" || t == nil || t.Kind() != reflect.Pointer || t.Elem().Kind() != reflect.Struct || t.Elem().Name() == "" {
		panic("interp: invalid LLI type " + name)
	}
	if prev, dup := lliTypes.LoadOrStore(name, t.Elem()); dup && prev != t.Elem() {
		panic("interp: duplicate LLI type " + name)
	}
	lliTypes.LoadOrStore(t.Elem().PkgPath()+"."+t.Elem().Name(), t.Elem())
}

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
	classes  func(string, [4]uint64) uint64
	objects  []*[lliPageSize]reflect.Value
	count    uint64
	strings  map[string]uint64
	closures map[lliClosure]uint64
	scalars  map[any]uint64
	slots    map[uint64]lliVector
	running  atomic.Int32 // active interpreter stacks, -1 once closed
	drain    atomic.Bool
	dispose  func()
	callback func(string, *[6]uint64) (uint64, error)
	err      error
	pending  any
}

// A growing flat handle slice needs increasingly large contiguous regions
// even if the heap has ample free space. Fixed pages also keep IDs stable.
const lliPageSize = 256

func (s *lliSession) hold(v reflect.Value) uint64 {
	n := s.count
	if n%lliPageSize == 0 {
		s.objects = append(s.objects, new([lliPageSize]reflect.Value))
	}
	s.objects[n/lliPageSize][n%lliPageSize] = v
	s.count++
	return s.count
}
func (s *lliSession) object(id uint64) reflect.Value {
	if id == 0 || id > s.count {
		panic(fmt.Sprintf("invalid host handle %d", id))
	}
	n := id - 1
	return s.objects[n/lliPageSize][n%lliPageSize]
}

// Reuse immutable words but never intern addressable values or mutable host
// objects. A closure describes the callback code and capture addresses only.
func (s *lliSession) literal(str string) uint64 {
	if id := s.strings[str]; id != 0 {
		return id
	}
	if s.strings == nil {
		s.strings = make(map[string]uint64)
	}
	id := s.hold(reflect.ValueOf(str))
	s.strings[str] = id
	return id
}
func (s *lliSession) closure(v lliClosure) uint64 {
	if id := s.closures[v]; id != 0 {
		return id
	}
	if s.closures == nil {
		s.closures = make(map[lliClosure]uint64)
	}
	id := s.hold(reflect.ValueOf(v))
	s.closures[v] = id
	return id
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
	case reflect.Slice:
		if word != 0 {
			value := s.object(word)
			if slots, ok := value.Interface().(lliVector); ok {
				v = reflect.MakeSlice(t, len(slots), len(slots))
				for i, x := range slots {
					v.Index(i).Set(s.decode(t.Elem(), x))
				}
			} else {
				v.Set(value)
			}
		}
	case reflect.String, reflect.Pointer, reflect.Struct, reflect.Interface:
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
	case reflect.Struct:
		// A later pointer-receiver method may mutate this value.
		dst := reflect.New(v.Type()).Elem()
		dst.Set(v)
		return s.hold(dst)
	case reflect.String:
	default:
		panic(fmt.Sprintf("unsupported LLI result %v", v.Type()))
	}
	return s.hold(v)
}

func (s *lliSession) invoke(name string, receiver uint64, words [4]uint64) (result uint64) {
	defer func() {
		if v := recover(); v != nil {
			s.pending = v
			s.err = fmt.Errorf("interp: LLI call %q: %v", name, v)
		}
	}()
	// Even after a failed host call, the interpreter may finish storing
	// into a temporary before the current invocation can return an error.
	if receiver == 0 && name == "llgo.alloc" {
		return s.alloc(words[0])
	}
	if s.err != nil {
		return 0
	}
	if receiver == 0 {
		if name == "llgo.set" || name == "llgo.classes" || strings.HasPrefix(name, "llgo.new.") || strings.HasPrefix(name, "llgo.interface.") {
			if s.classes == nil {
				panic("LLI class support not linked")
			}
			return s.classes(name, words)
		}
		if name == "llgo.slice" {
			return s.vector(words[0], words[1])
		}
		if kind, ok := strings.CutPrefix(name, "llgo.box."); ok {
			return s.box(kind, words[0])
		}
	}
	var fn reflect.Value
	if receiver == 0 {
		if v, ok := lliFunctions.Load(name); ok {
			fn = v.(reflect.Value)
		}
	} else {
		recv := s.object(receiver)
		if recv.Kind() == reflect.Struct && recv.CanAddr() {
			recv = recv.Addr()
		}
		fn = recv.MethodByName(name)
	}
	if !fn.IsValid() {
		s.err = fmt.Errorf("interp: unknown LLI symbol %q", name)
		return 0
	}
	typ := fn.Type()
	if typ.NumIn() > len(words) || typ.NumOut() > 1 {
		s.err = fmt.Errorf("interp: unsupported LLI signature for %s: %v", name, typ)
		return 0
	}
	args := make([]reflect.Value, typ.NumIn())
	for i := range args {
		args[i] = s.decode(typ.In(i), words[i])
	}
	call := fn.Call
	if typ.IsVariadic() {
		call = fn.CallSlice
	}
	if values := call(args); len(values) > 0 {
		return s.encode(values[0])
	}
	return 0
}

type lliClosure struct {
	name     string
	captures [4]uint64
}

func (s *lliSession) status() error {
	if s.running.Load() > 0 {
		return errLLIBusy
	}
	return s.err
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
		s.count = 0
		s.strings = nil
		s.closures = nil
		s.scalars = nil
		s.classes = nil
		s.slots = nil
		s.callback = nil
		s.pending = nil
		if s.dispose != nil {
			s.dispose()
			s.dispose = nil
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
		// Re-entering a host procedure must preserve its Go panic token. Its
		// deferred recover can run only after LLVM has unwound the inner stack.
		defer func() {
			if s.pending != nil && s.running.Load() > 1 {
				token := s.pending
				s.pending, s.err = nil, nil
				panic(token)
			}
		}()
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
