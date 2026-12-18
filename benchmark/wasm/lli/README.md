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

## 4.2 · Browser

Build the standalone LLVM interpreter, then generate both forms of the
same smoke test with LLGo. The first build reuses the pinned, verified LLVM
20.1.8 and WASI SDK 33 archives from the adjacent browser LLVM experiment.
Set `LLVM_WASI_DIR` to its prepared build directory to work offline.

```sh
bash build-lli.sh
go run . -wasm -out build/smoke ./testdata/smoke
node --test test.mjs
python3 -m http.server 8140 --bind 127.0.0.1 --directory ..
```

Open <http://127.0.0.1:8140/lli/>. A worker instantiates the interpreter,
calls the kernel with different arguments and checks each result. It also
rejects malformed IR, a missing Wasm target and a wrong function signature,
then reloads text IR and bitcode in the same instance. The browser receives
IR and the interpreter. Code generation and linking take place only on the
build machine. The reactor uses a static process handle for LLVM's startup
probe and has no dynamic library loader.

The smoke report separates WebAssembly startup, bitcode loading and the
first three calls. These times exclude transfer. Capacity is the size of
the Wasm linear memory after the checks, not total browser memory. Only
use trusted fixtures. Verification cannot make arbitrary LLVM IR safe.
The desktop producer used LLVM 23.1.3. Newer LLVM releases can emit IR
the LLVM 20 reader does not recognize. Pin matching releases for other
programs or verify each artifact with the actual reader.
