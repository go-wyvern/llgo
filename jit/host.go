package jit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

// The runner inherits only the guest ends. Close our copies immediately so
// EOF wakes the host even if no host function is called.
func (c *Context) runWithHost(ctx context.Context, cmd *exec.Cmd) error {
	requests, send, err := os.Pipe()
	if err != nil {
		return err
	}
	defer requests.Close()
	receive, replies, err := os.Pipe()
	if err != nil {
		send.Close()
		return err
	}
	defer replies.Close()
	cmd.Env = append(cmd.Environ(), "LLGO_JIT_HOST_FD="+strconv.Itoa(3+len(cmd.ExtraFiles)))
	cmd.ExtraFiles = append(cmd.ExtraFiles, send, receive)
	err = cmd.Start()
	send.Close()
	receive.Close()
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		// Goexit also runs defers. Never leave a guest waiting on a host
		// goroutine that has gone away or a failed binding it cannot use.
		hostErr := errors.New("jit: host service exited without returning")
		defer func() {
			if failure := recover(); failure != nil {
				hostErr = fmt.Errorf("jit: host service panic: %v", failure)
			}
			if hostErr != nil {
				_ = cmd.Process.Kill()
			}
			replies.Close()
			requests.Close()
			done <- hostErr
		}()
		hostErr = c.ServeHost(ctx, requests, replies)
	}()
	err = cmd.Wait()
	// A descendant may have inherited a descriptor. Do not wait for it.
	requests.Close()
	replies.Close()
	select {
	case hostErr := <-done:
		if hostErr != nil {
			return hostErr
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	return err
}
