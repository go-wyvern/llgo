//go:build darwin && arm64 && cgo && !ios && !llgo

package interp

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"
	"sync"
	"syscall"

	"github.com/xgo-dev/llgo/interp/internal/hostwire"
)

// Compile the same framing code on both sides, without requiring the script's
// module to depend on LLGo or the host application's sources.
//
//go:embed internal/hostwire/message.go
var protocol []byte

//go:embed internal/hostwire/client_darwin.go
var client []byte

func (h hostPackages) sources() map[string]map[string][]byte {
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
			packages[wirePath] = map[string][]byte{"message.go": protocol, "client.go": client}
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

type hostSession struct {
	ctx      context.Context
	hosts    hostPackages
	requests io.Reader
	replies  io.Writer
}

func (h hostPackages) serve(ctx context.Context, requests io.Reader, replies io.Writer) error {
	s := hostSession{ctx, h, requests, replies}
	result, err := s.dispatch()
	// os.Exit can close the pipes even in the middle of a callback.
	// Leave the guest status to the runner's exit-reporting path.
	if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) || errors.Is(err, syscall.EPIPE) {
		return nil
	}
	if err != nil {
		return err
	}
	if result != nil {
		return errors.New("interp: unexpected callback response")
	}
	return nil
}

// While a host function waits for a callback result, that callback can make
// its own host calls. Process them on the same connection in stack order.
func (s *hostSession) dispatch() (*hostwire.Message, error) {
	for {
		tag, req, err := hostwire.Receive(s.requests)
		if err != nil {
			return nil, err
		}
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
		switch tag {
		case hostwire.Return:
			return req, nil
		case hostwire.Invoke:
			reply, err := s.invoke(req)
			if err != nil {
				return nil, err
			}
			if err := reply.Send(s.replies); err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("interp: invalid host request")
		}
	}
}

func (s *hostSession) invoke(req *hostwire.Message) (reply *hostwire.Message, err error) {
	var path, name, sig string
	defer func() {
		if v := recover(); v != nil {
			reply = nil
			if transport, ok := v.(callbackFailure); ok {
				err = transport.error
				return
			}
			err = fmt.Errorf("interp: host call %s.%s: %v", path, name, v)
		}
	}()
	req.Get(&path)
	req.Get(&name)
	req.Get(&sig)
	f := reflect.ValueOf(s.hosts[path].Funcs[name])
	if !f.IsValid() {
		return nil, fmt.Errorf("interp: unregistered host function %s.%s", path, name)
	}
	t := f.Type()
	if sig != t.String() {
		return nil, fmt.Errorf("interp: incompatible host function %s.%s: image needs %s, got %s", path, name, sig, t)
	}
	var scope callbackScope
	args := make([]reflect.Value, t.NumIn())
	for i := range args {
		if t.In(i).Kind() == reflect.Func {
			var present bool
			req.Get(&present)
			if !present {
				args[i] = reflect.Zero(t.In(i))
				continue
			}
			if scope.session == nil {
				scope.session = s
				defer scope.close()
			}
			args[i] = scope.bind(i, t.In(i))
			continue
		}
		arg := reflect.New(t.In(i))
		req.Get(arg.Interface())
		args[i] = arg.Elem()
	}
	if req.Len() != 0 {
		return nil, fmt.Errorf("interp: unexpected arguments for %s.%s", path, name)
	}
	reply = hostwire.New(hostwire.Return)
	for _, result := range f.Call(args) {
		if result.Type() == reflect.TypeFor[error]() {
			e, _ := result.Interface().(error)
			reply.Put(&e)
		} else {
			reply.Put(result.Interface())
		}
	}
	return reply, nil
}

// A callback signature has no extra slot for transport failures. Propagate
// them through invoke without conflating a host panic with a closed pipe.
type callbackFailure struct{ error }

// A callback belongs only to its host invocation. Closing the scope prevents
// retained closures from using a later invocation's connection.
type callbackScope struct {
	mu      sync.Mutex
	session *hostSession
}

func (c *callbackScope) close() {
	c.mu.Lock()
	c.session = nil
	c.mu.Unlock()
}

func (c *callbackScope) bind(index int, t reflect.Type) reflect.Value {
	return reflect.MakeFunc(t, func(args []reflect.Value) []reflect.Value {
		if !c.mu.TryLock() {
			panic("interp: simultaneous script callbacks in one host call")
		}
		defer c.mu.Unlock()
		s := c.session
		if s == nil {
			panic("interp: expired script callback")
		}
		call := hostwire.New(int32(index))
		for _, arg := range args {
			call.Put(arg.Interface())
		}
		if err := call.Send(s.replies); err != nil {
			panic(callbackFailure{err})
		}
		reply, err := s.dispatch()
		if err != nil {
			panic(callbackFailure{err})
		}
		results := make([]reflect.Value, t.NumOut())
		for i := range results {
			v := reflect.New(t.Out(i))
			reply.Get(v.Interface())
			results[i] = v.Elem()
		}
		if reply.Len() != 0 {
			panic("invalid script callback response")
		}
		return results
	})
}
