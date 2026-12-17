// Package jit builds and runs trusted LLGo programs on Darwin/arm64.
// Each Run owns a fresh native process so LLGo and Go never share a heap,
// thread-local state, function pointers or garbage collector roots.
package jit

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/xgo-dev/llgo/internal/build"
	"github.com/xgo-dev/llgo/internal/jit"
)

// Context configures future programs. Dir is the module and working directory.
// Runner names the native executable built by internal/jit/runner/build.sh.
type Context struct {
	Dir, Runner    string
	Stdin          *os.File
	Stdout, Stderr io.Writer

	// ReportExit returns an explicit os.Exit(n) as (n, nil), preserving
	// its full value. Requires an executable image built with exit reporting.
	// Other failures, including panics, still return a runner error.
	ReportExit bool

	// Packages provides additional Go files by import path and filename.
	Packages map[string]map[string][]byte
	// ServeHost handles guest requests over a private pair of pipes. The guest
	// writes to LLGO_JIT_HOST_FD and reads from the following descriptor.
	// Returning an error terminates the guest. ServeHost must honor ctx.
	ServeHost func(context.Context, io.Reader, io.Writer) error
}

func NewContext() *Context {
	return &Context{Runner: "llgo-jit", Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
}

// Program owns one image and at most one running guest. Call Close after use.
type Program struct {
	config           Context
	path, name, temp string

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	closed bool
}

// The compiler has process-wide target and cache state.
var compiler sync.Mutex

// Build compiles a Go main file supplied as bytes. Its imports (including
// host packages) are built by LLGo and captured with the two IR modules.
func (c *Context) Build(name string, source []byte) (*Program, error) {
	dir, err := os.MkdirTemp("", "llgo-program-*")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "program.llgo")
	if err := c.buildFile(name, source, path, jit.Executable); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return &Program{config: *c, path: path, name: name, temp: dir}, nil
}

// BuildLibrary writes a native image for a host using jit/native/loader.h.
// Loading initializes the runtime and packages, leaving calls to exported
// functions to the host. The command-line runner rejects library images.
func (c *Context) BuildLibrary(name string, source []byte, output string) error {
	return c.buildFile(name, source, output, jit.Library)
}

func (c *Context) buildFile(name string, source []byte, path string, kind jit.ImageKind) error {
	return jit.WriteImageFile(path, func(w io.Writer) error {
		return c.buildImage(name, source, w, kind)
	})
}

func (c *Context) buildImage(name string, source []byte, w io.Writer, kind jit.ImageKind) error {
	compiler.Lock()
	defer compiler.Unlock()
	opts := build.JITImageOptions{Kind: kind, ReportExit: c.ReportExit, Packages: c.Packages}
	return build.BuildJITImage(c.Dir, name, source, w, opts)
}

// CompileIR builds an executable image in memory in the same format as Program.Save.
func (c *Context) CompileIR(name string, source []byte) ([]byte, error) {
	var buf bytes.Buffer
	if err := c.buildImage(name, source, &buf, jit.Executable); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// RunIR executes a trusted image with name as argv[0]. The runner maps a
// private copy of the image by path, leaving stdin available to the guest.
func (c *Context) RunIR(ctx context.Context, ir []byte, name string, args ...string) (int, error) {
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	f, err := os.CreateTemp("", "llgo-ir-*.llgo")
	if err != nil {
		return -1, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(ir)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return -1, err
	}
	p := &Program{config: *c, path: f.Name()}
	return p.RunAs(ctx, name, args...)
}

// Load refers to an existing image. The native runner checks the complete
// image, target and checksum on each Run. Close leaves the file in place.
func (c *Context) Load(path string) (*Program, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("llgo: expected a regular image file")
	}
	return &Program{config: *c, path: path, name: filepath.Base(path)}, nil
}

// Save atomically replaces path with a copy of the program image.
func (p *Program) Save(path string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return os.ErrClosed
	}
	return jit.CopyImage(path, p.path)
}

// Run returns the program's exit code and the runner error, if any.
// A guest panic terminates the guest with status 2 and an *exec.ExitError.
func (p *Program) Run(args ...string) (int, error) {
	return p.RunContext(context.Background(), args...)
}

// RunContext runs the program until it exits, ctx expires or Shutdown is called.
func (p *Program) RunContext(ctx context.Context, args ...string) (int, error) {
	return p.RunAs(ctx, p.name, args...)
}

// RunAs is like RunContext but uses name as argv[0], even when name is empty.
func (p *Program) RunAs(ctx context.Context, name string, args ...string) (int, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return -1, os.ErrClosed
	}
	if p.cancel != nil {
		p.mu.Unlock()
		return -1, errors.New("llgo: program already running")
	}
	ctx, cancel := context.WithCancel(ctx)
	p.cancel, p.done = cancel, make(chan struct{})
	p.mu.Unlock()
	defer func() {
		cancel()
		p.mu.Lock()
		p.cancel = nil
		close(p.done)
		p.mu.Unlock()
	}()

	c := p.config
	cmd := exec.CommandContext(ctx, c.Runner, append([]string{"--image", p.path, "--", name}, args...)...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = c.Dir, c.Stdin, c.Stdout, c.Stderr
	// A descendant may inherit the output pipes even after the runner
	// exits. Bound the time Close and Shutdown can wait for those pipes.
	cmd.WaitDelay = 2 * time.Second
	code, err := c.runCommand(ctx, cmd)
	if err != nil && ctx.Err() != nil {
		return -1, ctx.Err()
	}
	return code, err
}

func (c *Context) runCommand(ctx context.Context, cmd *exec.Cmd) (int, error) {
	var status *os.File
	if c.ReportExit {
		f, err := os.CreateTemp("", "llgo-exit-*")
		if err != nil {
			return -1, err
		}
		defer f.Close()
		// No reader can block on descriptors inherited by grandchildren.
		if err := os.Remove(f.Name()); err != nil {
			return -1, err
		}
		cmd.ExtraFiles = []*os.File{f}
		cmd.Env = append(cmd.Environ(), "LLGO_JIT_EXIT_FD=3")
		status = f
	}
	var err error
	if c.ServeHost != nil {
		err = c.runWithHost(ctx, cmd)
	} else {
		err = cmd.Run()
	}
	code := cmd.ProcessState.ExitCode()
	if status != nil && code >= 0 {
		// Only os.Exit writes a status. A panic may also terminate with code 2.
		var buf [8]byte
		if _, readErr := status.ReadAt(buf[:], 0); readErr == nil {
			guest := int(binary.LittleEndian.Uint64(buf[:]))
			if _, exited := err.(*exec.ExitError); guest&255 == code && (err == nil || exited) {
				return guest, nil
			}
		}
	}
	return code, err
}

// Shutdown stops and reaps the current guest. The program can be run again.
func (p *Program) Shutdown() {
	p.stop(false)
}

func (p *Program) stop(closing bool) {
	p.mu.Lock()
	if closing {
		p.closed = true
	}
	cancel, done := p.cancel, p.done
	p.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// Close stops the guest and releases any temporary image owned by Build.
func (p *Program) Close() error {
	p.stop(true)
	if p.temp != "" {
		return os.RemoveAll(p.temp)
	}
	return nil
}
