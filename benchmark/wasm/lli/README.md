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

## 4.3 · Particle workloads

After the 4.2 build, use the same Go toolchain for the LLGo generator and
the isolated ixgo benchmark. Put matching LLVM `llc` and `wasm-ld` on PATH.

```sh
bash build-compare.sh
node --test compare.test.mjs
```

Select [Compare](http://127.0.0.1:8140/lli/?compare) on the local page.
The comparison loads the same Go file into ixgo 1.2.12 and LLGo. The LLGo
compiler produces one optimized bitcode file per case. The interpreter reads
that file. The compiled path lowers the identical bitcode with llc and links
a standalone kernel. Chrome then compiles the resulting Wasm. This isolates
steady-state execution from compilation and dynamic loading.

Each path runs 16 warm-up and 64 measured inputs. The worker checks four
reference answers and compares every other input against compiled Wasm.
Times are in milliseconds. Compiled samples average 256 calls with the same
seed for timer resolution. Each interpreted sample is one call. The reported
percentiles use nearest ranks. The budget column counts samples above
1000/60 ms.

These synthetic workloads use an ordinary Go function with a single int32
argument and result. Each call initializes a deterministic 50 × 30 board,
advances the 48 × 28 interior in place from bottom to top and left to right,
and hashes 30 padded rows. For seed 42, the board starts with 325 sand cells,
337 water cells and 682 empty cells. A border occupies the other 156 cells.

- The compact kernel compares density directly. It models lateral water flow,
  diagonal sand slides and downward displacement. It omits the material lists,
  gas diffusion and reaction checks.
- The general kernel tests membership in packed lists, includes a simple gas
  exchange and checks two eight-neighbor reaction stencils. This keeps the
  extra work of a multi-material simulation even in a sand and water scene.
  The helper functions are eligible for ordinary LLVM inlining.

Both kernels use byte arrays, integer arithmetic and a deterministic random
sequence. The 64-byte stride and masked indices let LLVM eliminate bounds
failure paths. The board is private to one instance. Each call resets the
active area and must run serially. The timings include seeding and checksum
work that the original simulation does not repeat each frame. Neither kernel
measures host calls, dynamic list values, scheduler, GC or rendering costs.
Do not convert throughput directly to game FPS.

| Seed | Compact | General |
| ---: | ---: | ---: |
| 0 | -396654692 | -508532640 |
| 42 | 1382999673 | 189339461 |
| 30746682 | -1017171869 | 1269130639 |
| -1 | -939482626 | -677973574 |

### Observations on Apple silicon, foreground Chrome 157

| Workload | Compiled p50 / p95 | LLVM interpreter p50 / p95 | ixgo p50 / p95 |
| --- | ---: | ---: | ---: |
| Compact | 0.0051 / 0.0055 | 2.0 / 2.2 | 3.4 / 6.0 |
| General | 0.0137 / 0.0145 | 12.8 / 13.0 | 16.5 / 32.0 |

A separate local diagnostic used the original LLGo-generated inner particle
loop from project 30746682 with the actual Go interface layout, boxed values,
structure returns and by-value arguments. It used a 50 × 30 mixed scene,
including the border, on a 100-cell stride. Static test functions supplied
the list and numeric operations, deterministic randomness and a small pool
for temporary boxes. The test omitted GC roots, scheduling, drawing and
comment-only calls. The input and host are private and are not distributed
with the two synthetic cases.

The worker subtracted a matched setup and checksum control for each seed,
discarded eight warm-ups and checked all 32 measured results against an
independent integer implementation. The interpreter took **138.9 ms p50,
145.0 ms p95** per update. All 32 samples exceeded the 16.67 ms frame budget.
Compiled Wasm made from the same 54,444-byte bitcode with equivalent static
host logic took **0.406 ms p50, 0.419 ms p95** (16 calls per sample). The
simplified integer kernels understate the cost of interpreting LLGo's
interface and method-call code. These figures describe one isolated update
on one computer. They do not measure a running game's FPS.

## 4.4 · LLGo host in one Wasm instance

The opt-in `llgo.lli` build links LLVM into an LLGo browser program. Use
the same LLVM archives as in 4.2, Emscripten and a native LLGo compiler.
No runtime library download, JS module linker or child Wasm instance is
needed. The example checks method lookup, repeated loading and an object
that remains reachable through a host handle across explicit collections.

```sh
export LLGO_ROOT="$(cd ../../.. && pwd)"
bash build-host.sh
export LLGO_LLI_ARCHIVE="$PWD/build/liblli.a"
go build -o build/llgo ../../../cmd/llgo
go run ../../../chore/llihost -o ../../../interp/testdata/lli/register_js_wasm.go ../../../interp/testdata/lli/api
llvm-as ../../../interp/testdata/lli/host.ll -o build/host.bc
GOOS=js GOARCH=wasm build/llgo build -tags=llgo.lli,llgo.wasm.nocallers \
  -pclntab=none -O1 -o "$PWD/build/host.wasm" ../../../interp/testdata/lli
node run-host.cjs
```

The generator imports the selected packages and registers their exported
non-generic functions once at host build time. Use `-only New,Open` to
limit the function set. Returned objects expose Go methods by reflection.
No guest proxy package is generated. The function table is process-wide.
Only provide trusted scripts with capabilities you intend them to have.

Set `ctx.Target = interp.TargetLLI` and call `ctx.RunIR(data)` with trusted
wasm32 LLVM text or bitcode in the interpreter ABI. The entry is
`i64 @main.main()`. A host call names a package function or a method on
a nonzero receiver handle. It carries up to four 64-bit arguments and
at most one result. Integers, float64 bits and booleans are passed by
value. Object and string handles refer to Go values retained for this run.
This ABI is separate from arbitrary LLGo post-ABI IR and the scalar Step
benchmarks. It does not implement variadic calls or multiple results.

## 4.5 · Persistent and reentrant callbacks

Use `module, err := ctx.StartLLI(ir)` for a program that subscribes to
events. The module retains closures and host handles after main returns.
Stop event delivery before `module.Close()`. Close reports a busy module
if a callback is still suspended. Late calls after Close return zero.
`ctx.RunIR` is the one-shot form. It closes the module after main.

The host test above also calls a closure synchronously from the host,
checks shared global storage, invokes it again after GC and exercises
a simulated frame wait (Go sleep and GC). A host panic stops further
host dispatch and appears in `module.Err()`. This is a host error boundary,
not Go stack unwinding across the C++ interpreter.

Each closure captures up to four words and accepts up to two arguments.
LLVMRunFunction drains its execution stack. For nested calls we lazily
allocate another interpreter stack in the same Wasm instance, redirect
its globals to the original storage and reuse it on later calls.
Memory grows with maximum nesting and the number of handles retained
until Close. Only one live program per single-threaded worker is supported.

## 4.6 · In-browser Go source to LLVM IR

Use the host built above. Add the host package metadata when building
source. Only the IR and matching host are needed to replay a saved program.

```sh
go run ../../../chore/wasmimports -o build/imports.zip ../../../interp/testdata/lli/api
node run-host.cjs build build/host.bc build/imports.zip
```

```go
ctx := interp.NewContext()
ctx.Target = interp.TargetLLI
imports, err := interp.ReadImports(bundle)
if err != nil { return err }
ctx.Imports = imports
ir, err := ctx.CompileIR("main.go", source)
if err != nil { return err }
_, err = ctx.RunIR(ir)
return err
```

The host prepares a trusted export-data archive once. Metadata enables
type checking, while the linked function registry supplies implementations.
Use `CompileLLI` for several selected Go files, or `CheckPackage` and
`BuildSSA` to inspect a package. The browser can use the context as a
`types.Importer`. No build service, Go subprocess or LLVM machine-code
generator is required.

This experimental lowering uses the Go SSA frontend and emits wasm32 LLVM
text for the interpreter ABI. It supports scalar arithmetic, control flow,
package init, imported calls, object methods, and closures. The test
compiles an event subscription, recovers from a local panic, clears the
imports, and runs the saved IR twice. A single zero-argument deferred
literal in the entry block of a void function may test a direct recover
against nil. Panic payload access and unwinding across calls remain
unsupported. A positioned error identifies unsupported SSA instructions.
Use trusted input only. LLVM's interpreter can access the host's memory.
