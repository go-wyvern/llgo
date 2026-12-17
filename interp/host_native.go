//go:build darwin && arm64 && cgo && !ios && !llgo

package interp

import (
	"context"
	"errors"
	"io"
	"os"
	"syscall"

	"github.com/xgo-dev/llgo/interp/internal/hostwire"
)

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
			reply, err := s.hosts.invoke(req, s.callback, nil)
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

func (s *hostSession) callback(call *hostwire.Message) (*hostwire.Message, error) {
	if err := call.Send(s.replies); err != nil {
		return nil, err
	}
	return s.dispatch()
}
