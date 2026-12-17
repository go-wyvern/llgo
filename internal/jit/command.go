// Package jit starts the experimental native LLGo executor in its own process.
// It runs trusted LLVM code with the caller's permissions.
package jit

import (
	"bytes"
	"context"
	"os/exec"
)

// Command prepares a single execution of module (LLVM IR or bitcode).
// The module defines a C main(int, char **). The runner searches native
// archives in order and passes name and args to main as argv. Its exit status
// is the return value of main. Runner diagnostics go to stderr.
//
// For this experiment stdin carries the module. Keep module unchanged until
// the command finishes.
func Command(ctx context.Context, runner string, module []byte, archives []string, name string, args ...string) *exec.Cmd {
	argv := make([]string, 0, len(archives)+2+len(args))
	argv = append(argv, archives...)
	argv = append(argv, "--", name)
	argv = append(argv, args...)
	cmd := exec.CommandContext(ctx, runner, argv...)
	cmd.Stdin = bytes.NewReader(module)
	return cmd
}
