//go:build llgo.jit

package hostwire

import (
	"os"
	"sync"
	"syscall"
)

// Both files are inherited from the runner. The interpreter reserves fd 3
// for exit reports. Capture the connection before a script can clear its env.
var requests, replies *os.File

func init() {
	if os.Getenv("LLGO_JIT_HOST_FD") == "4" {
		os.Unsetenv("LLGO_JIT_HOST_FD")
		syscall.CloseOnExec(4)
		syscall.CloseOnExec(5)
		requests = os.NewFile(4, "host requests")
		replies = os.NewFile(5, "host replies")
	}
}

// Callback adapts a typed closure without sending its address to the host.
type Callback func(*Message, *Message)

// At most one goroutine owns the pipes. A callback yields ownership so it can
// make nested host calls. Finish inner exchanges before returning to the host.
var turn = sync.NewCond(new(sync.Mutex))
var depth int

func callback(fn Callback, args *Message) (reply *Message) {
	depth++
	frame := depth
	turn.L.Unlock()
	defer func() {
		turn.L.Lock()
		for frame != depth {
			turn.Wait()
		}
		depth--
		turn.Broadcast()
		if v := recover(); v != nil {
			text := "interp: panic in script callback"
			if reason, ok := v.(string); ok {
				text += ": " + reason
			}
			reply = Failed(text)
		}
	}()
	reply = New(Return)
	fn(args, reply)
	return
}

// Call is used only by generated guest functions.
func Call(path, name, signature string, args []any, results ...any) {
	if requests == nil {
		panic("interp: missing host connection")
	}
	req := New(Invoke)
	req.Put(path)
	req.Put(name)
	req.Put(signature)
	for _, arg := range args {
		if cb, ok := arg.(Callback); ok {
			req.Put(cb != nil)
		} else {
			req.Put(arg)
		}
	}

	turn.L.Lock()
	defer turn.L.Unlock()
	for {
		if err := req.Send(requests); err != nil {
			panic(err)
		}
		tag, reply, err := Receive(replies)
		if err != nil {
			panic(err)
		}
		switch tag {
		case Return:
			for _, dst := range results {
				reply.Get(dst)
			}
			if reply.Len() != 0 {
				panic("interp: invalid host response")
			}
			return
		default:
			req = callback(args[tag].(Callback), reply)
		}
	}
}
