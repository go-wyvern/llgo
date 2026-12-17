// Package jit starts the experimental native LLGo executor in its own process.
// It runs trusted LLVM code with the caller's permissions.
package jit

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"strconv"
)

// Program owns the generated C entry module and an optional separate Go main
// package. Both are LLVM IR or bitcode. Archives are searched in link order.
type Program struct {
	Entry, Main         []byte
	Archives, Libraries []string
	// GCInit names the optional allocation-free LLGo function that configures
	// BDWGC before the runner registers writable program memory.
	GCInit string
}

// Command passes name and args to the C entry as argv. The runner returns its
// exit status and writes loader diagnostics to stderr. Keep the program and
// its native inputs alive until the command finishes.
func (p Program) Command(ctx context.Context, runner, name string, args ...string) *exec.Cmd {
	var argv []string
	var input io.Reader = bytes.NewReader(p.Entry)
	if len(p.Main) != 0 {
		// Frame the two modules without writing temporary files or joining
		// LLVM modules owned by different compilation contexts.
		argv = append(argv, "--entry-size="+strconv.Itoa(len(p.Entry)))
		input = io.MultiReader(input, bytes.NewReader(p.Main))
	}
	if p.GCInit != "" {
		argv = append(argv, "--gc-init="+p.GCInit)
	}
	argv = append(argv, p.Archives...)
	for _, path := range p.Libraries {
		argv = append(argv, "--dylib="+path)
	}
	argv = append(argv, "--", name)
	argv = append(argv, args...)
	cmd := exec.CommandContext(ctx, runner, argv...)
	cmd.Stdin = input
	return cmd
}
