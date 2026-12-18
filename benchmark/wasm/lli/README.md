# LLGo IR interpreter probe

## 4.1 · Desktop

Run from this directory with the native LLGo build environment. The kernel
must be a trusted, self-contained Go main package defining
`func Step(int32) int32`. The experiment calls this function directly,
without running package initializers or starting another Go runtime.

```sh
export LLGO_ROOT="$(cd ../../.. && pwd)"
mkdir -p build
go test -count=1 .
go run . -out build/native ./testdata/smoke
```

The command asks the LLGo compiler for a target-lowered LLVM module,
retains the entry and its dependencies, and writes text IR and bitcode.
It disposes of the compiler's program, opens the saved bitcode in a new
LLVM context and calls `LLVMCreateInterpreterForModule` via the Go bindings.
There is no JIT fallback. The expected outputs for 0, 42, -1 and 42 are
885233038, 1856684944, 744478075 and 1856684944. The test also compares
boundary inputs with Go and loads the same file twice.

Use `-wasm` to emit IR with the JS target layout for a Wasm interpreter.
Never execute a desktop module with a different pointer layout.
This probe does not implement general Go program execution, external
host calls, GC, goroutines or suspension. Only run known fixtures.
