package interp

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"

	"github.com/xgo-dev/llgo/interp/internal/jsimage"
)

// Compile builds a single Go main file without executing it. The caller owns
// the bytes and can save them unchanged for Run on a compatible host.
// Interpreter generates LLVM text. For a browser target JIT requires the
// Wasm build toolchain and returns a dylink.0 module. Unavailable compilers
// return an error wrapping ErrUnsupported.
func (c *Context) Compile(filename string, source []byte) ([]byte, error) {
	if err := c.runContext().Err(); err != nil {
		return nil, err
	}
	target, err := c.outputTarget()
	if err != nil {
		return nil, err
	}
	return c.compileTarget(target, filename, source)
}

func (c *Context) outputTarget() (string, error) {
	target := c.Target
	switch target {
	case "":
		if runtime.GOOS == "js" {
			target = TargetLLI
		}
	case TargetLLI, TargetJSModule, TargetJSWasm:
	default:
		return "", fmt.Errorf("interp: unknown target %q", target)
	}
	switch c.Mode & (Interpreter | JIT) {
	case Interpreter:
		return TargetLLI, nil
	case JIT:
		if target != "" {
			return TargetJSModule, nil
		}
	}
	return target, nil
}

// Run executes a trusted program on a compatible host, without the original
// source or compiler. Neither Mode nor Target participates in dispatch.
// Supported formats are LLGo interpreter IR (text or bitcode), dynamic Wasm
// modules, standalone browser images and native JIT images. An image can
// contain executable JavaScript. No format is a sandbox for untrusted input.
func (c *Context) Run(code []byte) (int, error) {
	if err := c.runContext().Err(); err != nil {
		return -1, err
	}
	target, err := imageTarget(code)
	if err != nil {
		return 2, err
	}
	return c.runTarget(target, code)
}

func (c *Context) runTarget(target string, code []byte) (int, error) {
	switch target {
	case TargetLLI:
		return c.runLLI(code)
	case TargetJSModule:
		return c.runJSModule(code)
	default:
		return c.runIR(code)
	}
}

// Identify only the container. The selected loader validates the module,
// including its ABI or checksum. Never pass unknown bytes to the native runner.
func imageTarget(code []byte) (string, error) {
	switch {
	case jsimage.HasHeader(code):
		return TargetJSWasm, nil
	case jsimage.HasNativeHeader(code):
		return "", nil
	case bytes.HasPrefix(code, []byte("\x00asm")):
		return TargetJSModule, nil
	case bytes.HasPrefix(code, []byte("BC\xc0\xde")), bytes.HasPrefix(code, []byte("\xde\xc0\x17\x0b")):
		return TargetLLI, nil
	case llvmText(code):
		return TargetLLI, nil
	}
	return "", errors.New("interp: unrecognized program format")
}

// LLVM assembly has no magic number. Look at its first top-level token,
// skipping leading whitespace and LLVM line comments without copying the IR.
func llvmText(src []byte) bool {
	for {
		src = bytes.TrimLeft(src, " \t\r\n")
		if len(src) == 0 {
			return false
		}
		if src[0] != ';' {
			break
		}
		_, src, _ = bytes.Cut(src, []byte("\n"))
	}
	switch src[0] {
	case '@', '%', '$', '!':
		return true
	}
	i := bytes.IndexAny(src, " \t\r\n=")
	if i < 0 {
		return false
	}
	switch string(src[:i]) {
	case "target", "source_filename", "module", "define", "declare", "attributes":
		return true
	}
	return false
}
