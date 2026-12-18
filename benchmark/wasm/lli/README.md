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
The host build downloads two matching LLVM 20.1.8 sources, verifies their
SHA-256 checksums, applies `testdata/suspend.patch` and recompiles just
the interpreter execution object. Its C++ ABI must match the WASI archives.
Keep Clang with wasm32 support, `patch` and `shasum` on PATH.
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
GOOS=js GOARCH=wasm build/llgo build -tags=llgo.lli,llgo.wasm.nocallers,llgo.wasm.fibercache \
  -pclntab=none -O1 -o "$PWD/build/host.wasm" ../../../interp/testdata/lli
node run-host.cjs
```

The generator imports the selected packages and registers their exported
non-generic functions and structs once at host build time. Use `-only New,Open` to
limit the function set. Returned objects expose Go methods by reflection.
No guest proxy package is generated. The function table is process-wide.
Only provide trusted scripts with capabilities you intend them to have.

Call `ctx.Run(data)` with trusted
wasm32 LLVM text or bitcode in the interpreter ABI. The entry is
`i64 @main.main()`. A host call names a package function or a method on
a nonzero receiver handle. It carries up to four 64-bit arguments and
at most one result. Integers, float64 bits and booleans are passed by
value. Object and string handles refer to Go values retained for this run.
This ABI is separate from arbitrary LLGo post-ABI IR and the scalar Step
benchmarks. Variadic arguments use a typed slice. Multiple results are unsupported.

## 4.5 · Persistent and reentrant callbacks

Use `module, err := ctx.StartLLI(ir)` for a program that subscribes to
events. The module retains closures and host handles after main returns.
Stop event delivery before `module.Close()`. Close reports a busy module
if a callback is still suspended. Late calls after Close return zero.
`ctx.Run` is the one-shot form. It closes the module after main.

The host test above also calls a closure synchronously from the host,
checks shared global storage, invokes it again after GC and exercises
a simulated frame wait (Go sleep and GC). A nested Go procedure can recover its original panic token
after the inner invocation returns from LLVM. Unhandled host panics are
reported as errors. The interpreter cannot unwind arbitrary guest frames.

Each closure captures up to four words and accepts up to two arguments.
LLVMRunFunction drains its execution stack. During a host call the
patched interpreter parks that stack in a reusable slot and exposes
an empty one for reentry. Calls share one LLVM module and one set of
globals. Suspended calls can resume out of order.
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
ctx := interp.NewContext(interp.Interpreter)
imports, err := interp.ReadImports(bundle)
if err != nil { return err }
ctx.Imports = imports
ir, err := ctx.Compile("main.go", source)
if err != nil { return err }
_, err = ctx.Run(ir)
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

## 4.7 · Script types in a linked browser host

For large host packages use `chore/wasmimports -handles`. It writes a
dependency prelude and replaces private, non-embedded fields with markers
that preserve field positions and comparability. These types are for
checking handle-based access. Their in-memory layout is unsuitable for
unsafe operations or conversion to an equivalent struct.

Run these steps on the desktop as part of the host build. Include embedded
types and struct fields in the host registry. The browser receives the
host, loader and matching metadata once. Keep the same registry when
replaying a saved module.

```sh
go run ../../../chore/wasmimports -handles -o build/imports.zip ../../../interp/testdata/lli/api
wasm-opt build/host.wasm --simplify-locals --reorder-locals -o build/browser.wasm
```

The final Binaryen passes reduce stack pressure during recursive AST
walks in V8. Use the matching LLGo Binaryen. The `llgo.lli` build also
allocates a larger fiber stack on memory32. Enable `llgo.wasm.fibercache`
to reuse those stacks between callbacks.

`interp/testdata/lli/classes.go` demonstrates a script type embedding a
host base and satisfying an interface with a private method. The host
invokes the script, clones the object using reflection, forces GC and
checks independent state. A stale callback must stay inactive on reload.
The test also checks recovery of a host control-flow panic.

This is an experiment for trusted modules in the LLGo wasm32 ABI.

- The first field must embed a registered host struct to expose a script
  object to Go. The bridge promotes the base methods at offset zero.
  Script methods called from Go have a pointer receiver and no parameters
  or results. Each live or retired method consumes one of 128 entry points
  in that Wasm instance. Clones reuse their original method table.
- Reflected fields support direct word-sized numeric fields, strings,
  registered struct values and pointers to other script classes. Host
  objects and escaping interpreter slots are retained until module close.
  Long-running programs may keep growing in memory.
- The interpreter is single-worker. Its callback and type ABI is
  experimental. Rebuild saved modules after changing the ABI.

### Full project check

A local browser harness used an unchanged external game package, its
`ispx.Init` entry point and an LLGo host with a generated registry of
selected exports. Only the generic interpreter, generators and fixtures
are in this repository. The harness and project files are local. This
check does not change the external CLI or its default Web distribution.

On an Apple M5 with Chrome 157 in the foreground, the four original
scripts (29,087 bytes) generated 38,724 bytes of Go and 1,448,046 bytes
of LLVM text. Desktop and browser IR matched byte for byte. The host
was 83,883,208 bytes with a 91,384-byte imports archive. A second load
used the saved text and game resources with zero scripts. Both runs
loaded the engine and one host Wasm. No separate game Wasm was observed.

| Input | initGame | Mixed sample | Game loop updates | Engine updates/s |
| --- | ---: | ---: | ---: | ---: |
| Source | 1,179.09 ms | 30.056 s | 11 (0.37/s) | 20.79 |
| Saved IR | 5.34 ms | 31.362 s | 9 (0.29/s) | 20.28 |

`initGame` measures project preparation before `startGame`. It excludes
interpreter startup and time to first paint. The probe drew sand and
water at a 90 FPS cap, checked both colors in the playfield and counted
a key query executed once per main loop. Browser and engine ticks
continued between script updates. These two short functional checks use
live input. They do not establish a sustained rate or a speed difference
between the two execution paths.

Before growth retries, a request to expand from 1,090,912,256 to
2,168,848,384 bytes exceeded the 2 GiB browser build limit and the host
exited unexpectedly. With `llgo.lli` the allocator retries with smaller
increments. Both runs reached the same failure and recovered. Peak
observed host linear memory across these samples was 1,309,147,136 bytes.
The fix does not address retention of live handles. Neither long-session
stability nor 60 script updates per second has been achieved.

## 5.1 · Mixed replay

Build the interpreter archive as in 4.4. Run this test from this directory
with Node, LLVM, Emscripten and the LLGo version of Binaryen on PATH.

```sh
export LLGO_LLI_ARCHIVE="$PWD/build/liblli.a"
go test -count=1 -run '^TestRunMixedImages$' -v ../../../interp
```

The test builds a single host with `llgo.lli,llgo.dylink`. It alternates
LLVM text and a saved Wasm module twice, selecting the opposite compiler
before every `Run`. Both must call the host successfully without changing
the context settings. The host also compiles and replays a script class.
The [mode table](../../../doc/design/wasm-modules.md#compile-once-and-replay)
describes the available compilers and loaders.

## 5.2 · Static WebAssembly backend and LLD

Prepare the WASI archives as in 4.2. Use matching native `llvm-config` and
`llvm-tblgen` on PATH (tested with LLVM 23). From this directory run

```sh
bash build-host.sh --with-compiler
export LLGO_LLI_COMPILER_ARCHIVE="$PWD/build/liblli-compiler.a"
go test -count=1 -run '^TestStaticWasmCompiler$' -v ../../../interp
```

For a custom host set `LLGO_LLI_ARCHIVE` to the absolute path of that
archive and add `llgo.wasmcompiler` alongside `llgo.lli,llgo.dylink`.
The default build still produces the smaller interpreter-only archive.

The pinned LLD 20.1.8 Wasm driver consumes one LLVM-generated PIC object
and writes directly into a reusable buffer. It uses no temporary files,
LTO, subprocess, worker or separately instantiated compiler. LLVM and LLD
share one copy of LLVM Support. An ordinary parse or link error returns
diagnostics and the next request can run. Only use trusted wasm32 LLGo IR.
The WASI build lacks process crash recovery, so a fatal backend error can
still terminate the host. Calls are synchronous on the host worker.

The fixture compiles `mix.ll` twice with different loop counts, checks
invalid IR and a missing export in between, collects the heap, then runs
both returned buffers through `Context.Run`. Chrome 157 loaded one
50,157,394-byte test host and created no Wasm instance during compilation.
Each run instantiated one shared-memory side module (885 and 883 bytes).
The two calls printed `1564431467` and `11355432`. This is a functional
test of the backend with already lowered LLGo IR.

## 5.3 · Compile scripts in the host

Set `ctx.Mode = interp.JIT` and populate `ctx.Imports` from the host
metadata. `ctx.Compile("main.go", src)` checks Go source and invokes the
static compiler. See 5.8 for the native package ABI and required metadata. The returned bytes are
owned by the caller. Save them before changing the source. A browser
build without `llgo.wasmcompiler` returns `interp.ErrUnsupported` for this
mode. `interp.Interpreter` continues to emit LLVM IR.

## 5.4 · Shared host callbacks

Rebuild the compiler archive using the command in 5.2. The build now also
fetches the checksum-pinned LLGo Binaryen fork and compiles a small pass
registry for Asyncify. Set `JOBS` to limit parallel C++ builds. The loader,
host and generated modules must agree on shared Asyncify globals. The
extra transformation changes the module sizes reported for 5.2.

`TestStaticWasmCompiler` compiles source, drops its import metadata, and
loads the same stored Wasm twice in a context configured to compile IR.
Each load exercises a host object, a captured method receiver, GC and
callbacks suspended across `WaitNextFrame`. It then checks the original
LLVM interpreter path in the same instance. For the public API and
lifetimes see [browser script modules](../../../doc/design/wasm-modules.md).

## 5.5 · Large initializers and compiler memory

The script frontend coalesces adjacent stores of the same boxed integer
constant to successive slots of an array. A run of at least four uses
one immutable handle and a small fill loop. A change of value, Go type,
destination or basic block ends a run. The optimization is shared by
the interpreter and the browser compiler.

For a local 38,724-byte generated Go file, the same frontend and import
bundle produced the following sizes before and after this change. The
standalone LLVM/LLD probe includes a script marker in its input. The
last column is the probe's linear memory capacity, excluding the host
application and Asyncify.

| Version | LLVM text | Wasm before Asyncify | Probe memory |
| --- | ---: | ---: | ---: |
| Original | 1,448,046 B | 203,328 B | 53,608,448 B |
| With 60 fills | 228,393 B | 39,929 B | 20,447,232 B |

A second issue affected compiler runs under GC pressure. LLVM and
Binaryen may hold the only pointer to an allocation in a Wasm local.
The single-worker `llgo.wasmcompiler` runtime roots C allocations until
`free` and transfers that ownership across `realloc`. An unmatched C
allocation therefore remains live. Ordinary Go allocation and hosts
without the compiler retain the existing collection policy.

Run `go test ./interp/internal/llitext -run Fill` for the 6,000-element
case and boundaries. The static host test in 5.2 now expands its input
with 100 generated functions to put pressure on the allocator across
successive builds and a forced collection. Rebuild the compiler host
when changing the runtime.

## 5.6–5.7 · Browser build and replay

The external [ispx host](https://github.com/go-wyvern/spx/tree/e5c727cb15beb09600fd767d179a35dbdb1c91a7/cmd/ispx)
pins LLGo `c6303db10601`. It generates import metadata and host registrations
at build time. In the browser, the host calls `Compile` for source and
`Run` for either the resulting module or an existing project image. The
browser does not need to fetch a compiler module. The production host is
81,978,398 bytes uncompressed, plus 1,588,700 bytes for its JS loader.
The browser runtime and game share memory and a function table. The
graphics engine still loads separately.

To repeat the local check, build the matching host and loader per the
ispx instructions. Serve them and the project with cross-origin isolation.
Use the four original scripts of project 30746682 (29,087 bytes) with a
90 FPS cap. Capture the bytes at the dynamic loader, then use a fresh
host and replace all source files with the same `game.wasm` in the ZIP.
Compare the bytes and check the runtime loads exactly one game module.
Select sand and water, draw both in the playfield, check both colors
outside the palette, and continue alternating input for 30 seconds.
Leave the simulation running. Count the KeyZ query once per main loop
without pressing Z, and count engine updates separately.

A separate timing build of the same host captured `Compile` boundaries.
Editing a literal and restoring it in one session took 4,011 and 3,083 ms
for project preparation, including 3,736 and 2,914 ms inside `Compile`.
The modules differed. The restored 148,781-byte module matched the
production source build and the source-free replay byte for byte.
A saved module skips synchronous compilation. It still incurs the
host download, initialization, link and game startup costs.

Chrome 157 on Apple M5 reported a visible page, a blank-page refresh of
about 60 Hz and no keyboard focus. Use the numbers as functional samples.
Each row started a fresh production host. Preparation includes file upload
to the engine and `ispx_build`. It excludes engine initialization and
`ispx_start`. The last two columns measure the mixed interval only.

| Input | Preparation | Start | Mixed interval | Script updates | Engine updates/s |
| --- | ---: | ---: | ---: | ---: | ---: |
| Source | 2,164.78 ms | 264.58 ms | 30.148 s | 2 (0.07/s) | 9.52 |
| Saved browser Wasm | 3.56 ms | 252.80 ms | 30.067 s | 2 (0.07/s) | 9.08 |

Both production samples peaked at one script update in a one-second
bucket. Host linear memory reached 1,092,026,368 bytes in each. This
measures capacity, not live heap. The separate instrumented runs recorded
4 and 5 script updates respectively in about 30 seconds while other builds
were active. Input timing varies and the small counts give no evidence
of a steady-state speedup.

The 60 FPS goal remains unmet. The browser compiler still lowers script
operations to the shared word ABI. This project has 614 static calls
to `llgo_invoke`, including list operations within nested loops. That
count describes generated IR, not runtime call frequency. Profile the
host dispatch, boxing, suspension and GC costs before attributing the
slowdown to one of them.

### Desktop compiler control

A separate desktop build of the same four scripts used the full LLGo
package compiler with the **exact production host** passed to `-host`.
The module was 2,047,624 bytes. A module built against the instrumented
host had different imports and failed to render particles with the
production host. Do not interchange these host builds.

The matched desktop module loaded through the same `Run` API. During
30.011 seconds of mixed sand and water it completed 1,319 updates
(43.95/s), peaked at 54 in one second and reached a minimum of 35 over
sliding one-second windows. Its p95 update interval was 26.84 ms.
Both materials appeared in this sample. It processed more live input than
the slow script module, so these runs do not represent identical particle
counts or a controlled speed ratio. Neither path sustained 60 FPS.

## 5.8 · Native package generation in the browser

The browser JIT now uses the same Go package compiler as desktop
`TargetJSModule`. The in-memory path runs Go SSA, LLGo lowering, the
aggregate and C ABI passes and `jsmodule.Prepare`. It then passes the
module handle to the statically linked LLVM WebAssembly backend, LLD
and Binaryen. There is no IR text round trip. Both paths use the same
module interface. Desktop driver flags, LLVM versions and final Binaryen
passes can differ, so compare imports and behavior across compilers.

1. Rebuild the 5.2 archive with `bash build-host.sh --with-compiler`.
   Keep `build/llvm-wasm` beside `build/liblli-compiler.a`. The build uses
   Python 3, the Go bindings pinned in `go.mod` and the LLVM 20 WASI SDK.
   It uses cgo only to extract declarations. The generated Go bindings
   call the compiled C API directly, including four-byte C handle arrays
   on the eight-byte Go pointer layout.
2. Generate the matching package archive with
   `go run github.com/xgo-dev/llgo/chore/wasmimports -native -o imports.zip package...`.
   Existing hosts using `-handles` with the compiler archive and bindings
   select full layouts automatically. The metadata includes private LLGo
   runtime types for lowering. The source importer cannot import that
   package. Frontends using `Context.Import` can safely add synthetic
   methods to their own copy of the type graph.
3. Link the host with `llgo.lli,llgo.wasmcompiler,llgo.dylink`. The
   build uses a private workspace for the Wasm bindings. Keep all native
   host symbols used by the script reachable. Keep interpreter registrations
   when the host also accepts interpreted IR.
4. Load the metadata with `interp.ReadImports`, assign `ctx.Imports` and
   call `ctx.Compile` in `interp.JIT` mode. Reuse the returned `game.wasm`
   directly in `Run` or `StartModule` on an ABI-compatible host. Unsubscribe
   retained native callbacks before closing the module.
5. From the repository root, run the mixed compiler and replay regression.

```sh
LLGO_LLI_COMPILER_ARCHIVE="$PWD/benchmark/wasm/lli/build/liblli-compiler.a" \
  go test -count=1 -timeout=20m ./interp -run '^TestStaticWasmCompiler$'
```

The regression also checks compilation after LLD resets LLVM's command
line options, including an exception path in a later module. The older
`__llgo_script_v1` format still has a separate loader and the interpreter
continues to compile to IR. Only run trusted code and matching archives.

### Project 30746682 in Chrome

Used the external host from 5.7, unchanged at `e5c727cb15be`, in a
temporary workspace with this LLGo checkout. Ran its base build script
with the default `-O1` setting. The host is 114,295,465 bytes and its
matching loader is 1,746,755 bytes. The project ZIP contains 29,087
bytes of original script source and uses a 90 FPS cap.

Chrome 157 on Apple M5 compiled all four scripts in `ispx.wasm`.
Captured the result at the browser loader and verified the 3,378,543
bytes against a fresh host loading a ZIP with the scripts removed.
All four runs used SHA-256
`190f02b4cb12c91d525d94bc65d2c6163ace4f30dd1260e75fe424ac9d6e2822`.
The game imported the host memory and table and used 1,329 imports.
It exposed both native main entries and no script marker or
`llgo_invoke` import. The graphics engine still loads separately.

Each fresh page was visible and focused during measurement. The blank
page ran at 60 Hz. As in 5.7, count the key query made once per script
update and verify sand and water pixels outside the palette. Alternate
live input for 30 seconds. Preparation includes the engine file update
and `ispx_build`, excluding host initialization and `ispx_start`.

| Input | Preparation (ms) | Script updates/s | Peak 1 s | Lowest sliding 1 s | p95 (ms) | Longest (ms) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Source 1 | 41,674.90 | 23.83 | 32 | 16 | 56.88 | 60.78 |
| Release 1 | 35.19 | 39.92 | 51 | 30 | 31.06 | 244.33 |
| Source 2 | 38,282.70 | 17.70 | 24 | 14 | 70.11 | 74.34 |
| Release 2 | 36.51 | 30.08 | 51 | 16 | 125.71 | 225.90 |

Across two mixed samples per input, source runs completed 1,247 updates
in 60.071 seconds (20.76/s). Saved runs completed 2,101 in 60.025 seconds
(35.00/s). The script, engine and pen counters tracked one another.
The initial `ispx_build` call alone took 41.67 and 38.28 seconds from
source, and 32.01 and 33.56 ms with the saved game. These numbers include
the frontend work done inside that call. The browser can block until it
returns. Peak observed host linear memory capacity was 1,924 MiB after
compiling and 1,043 MiB after playing the saved game. This measures
capacity. Live heap size was not instrumented.

The 60 FPS target remains unmet. Release replay skips compilation but
still had frame gaps exceeding 200 ms. Read these as functional samples.
Input timing, particle counts, VM warmup and memory pressure vary between
runs. The tests do not attribute the difference to a particular phase of
GC or code generation.

During debugging, unoptimized host code could exceed the browser's
stack while reading deeply recursive metadata. The generator now emits
dependencies before users and breaks cycles starting with smaller graphs.
Very small Wasm stacks can still overflow. CPU sampling also found repeated
allocator scans after C++ frees. Compiler C allocations now rewind the
cursor only for the most recent run of blocks. Free holes are reusable at
the next wrap. Other allocation modes keep their previous policy.

## 5.9 · Browser compiler lifetime and saved module replay

Rebuild `liblli-compiler.a` with `bash build-host.sh --with-compiler`,
the LLGo driver, and the host and its JS loader. The compiler uses a new
buffer release entry. The [memory and code generation notes](../../../doc/design/wasm-modules.md)
describe the lifetime of the LLVM context and the per-host method facts.

Use the same package set, runtime and ABI for both builds. In a host that
guards its compiler imports with `llgo.wasmcompiler`, generate the same
imports and registrations as in 5.8, then build from the host package.
Use separate output directories, each with its own `wasm_exec.js`.
Set `LLGO_LLI_ARCHIVE` to the absolute path of the rebuilt archive.

```sh
mkdir -p "$OUT/editor" "$OUT/replay"
common=llgo.dylink,llgo.wasm.fibercache,llgo.wasm.nocallers
GOOS=js GOARCH=wasm "$LLGO" build -tags="llgo.lli,llgo.wasmcompiler,$common" \
    -pclntab=none -O3 -lto=full -goroutine-stack-size=512KB \
    -o "$OUT/editor/ispx.wasm" .
GOOS=js GOARCH=wasm "$LLGO" build -tags="$common" \
    -pclntab=none -O3 -lto=full -goroutine-stack-size=512KB \
    -o "$OUT/replay/ispx.wasm" .
```

The first host can compile source and replay saved modules. The second
one can run native modules using `interp.Run` and omits the LLVM tools.
Select one host and its matching loader at deployment. Test compatibility
before reusing a module across profiles. The host package must expose
the same symbols and method behavior for both tag sets.

### Project 30746682

Used the same unmodified external host revision `e5c727cb15be` as in 5.8,
with a temporary Go workspace pointing at the LLGo and runtime checkouts.
The compiler host was 118,074,237 bytes and the replay host 54,199,454
bytes. The original base script still builds at `-O1`. The two commands
above use the optimization flags from the earlier 3.8.8 replay tests.

Chrome 157 on Apple M5 compiled all four original scripts in the page.
The saved native module was 2,213,976 bytes with 816 imports, down from
3,378,543 and 1,329 in 5.8. No offline transformation was applied.
Removing the scripts from the ZIP and adding the captured `game.wasm`
produced the replay input. The loader received the same bytes in each
profile, SHA-256
`2b603267924ea4286e4226a3c1403a9e5d382a92b2df534c19ff1ea56d3d2b6c`.
The module imported the host memory and function table. The rendering
engine remained separate.

As in 5.8, verify sand and water pixels in the playfield, alternate live
input for 30 seconds with a 90 FPS cap, and count the script's key check
once per loop. The visible blank page ran at about 60 Hz. Read allocation
and GC counters from the host at the end of each engine dispatch.
These allocations include short-lived objects. Memory is linear capacity,
not the live heap or process RSS. Preparation includes the file update and
`ispx_build`, excluding initialization and `ispx_start`.

| Host and input | Prep ms | Script FPS | Low sliding 1 s | p95 ms | Max ms | GC count | KiB/update | Capacity MiB |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Compiler, source | 35,847.34 | 58.96 | 27 | 17.10 | 562.35 | 1 | 355.00 | 2,048 |
| Compiler, saved | 36.98 | 56.45 | 54 | 17.05 | 106.22 | 25 | 343.78 | 143.8 |
| Replay, saved 1 | 8.36 | 60.02 | 59 | 17.51 | 24.19 | 19 | 348.19 | 140.1 |
| Replay, saved 2 | 5.16 | 60.03 | 59 | 16.98 | 24.36 | 20 | 382.15 | 140.1 |
| Replay, saved 3 | 8.29 | 60.02 | 59 | 16.98 | 24.04 | 19 | 345.28 | 140.1 |

The three replay runs completed 5,403 updates in 90.018 seconds. Each full
one-second bucket had at least 60 updates. The minimum sliding count was
59. No gap exceeded 33.34 ms. These measurements match the earlier
3.8.8 replay rate within the precision of the foreground scheduler.
The strict target of 60 updates in every sliding second was missed.

The compiler host still stalls. The source run had about 122 MiB of
allocated heap blocks after preparation and one 544 ms engine update
with a GC at 28.9 seconds into the sample. For saved input on that same
host the median update containing a collection took 99.1 ms. These
durations include application work. A second compilation after scoping
loader metadata to the selected factory produced identical bytes but
lost focus before measurement and was excluded. The saved module was
verified again in the third replay. Keep source compilation and release
replay separate when reporting performance.

A separate idle-machine control used the unchanged base script with
`-O1`. With the same image hash, source preparation took 35.68 seconds and
averaged 53.33 updates/s. Saved preparation took 70.21 ms and averaged 50.75
updates/s. Maximum frame gaps were 623.66 and 118.78 ms respectively.
Earlier tests with other builds running had lower rates of 32–33/s.
The fast replay results require selecting the replay host and release
flags explicitly. No external project defaults were changed.

To isolate stack reuse, a diagnostic run with the 5.8 module on a host
with the stack fix reduced per-update allocation from 39,629 to 369 KiB
and end-of-run capacity from 1,043 to 144 MiB. Other builds were running
during the second sample. This is an allocation comparison only.

## 5.10 · Browser compilation in a disposable Worker

The [compiler worker API](../../../doc/design/wasm-modules.md#one-shot-browser-compiler-510)
keeps the compiler's Go type graphs and LLVM allocations out of the
runtime's heap. For project 30746682, use the two builds from 5.9 with
a freshly built LLGo driver. For this measurement the compiler used
the external base script at `-O1`, with the same tag set and stack size
as the editor build above. The runtime used the replay command at
`-O3 -lto=full`. Use an isolated Go workspace pointing at this LLGo
checkout for both builds.

Serve the runtime's `ispx.wasm` and matching JS loader at their normal
URLs. Serve the compiler build and its own loader under `/compiler/`.
In a test page using the external runner, call this after `initEngine`,
before `startGame`. Here `files` is the unzipped project map containing
`content` and `lastModified` for each path.

```js
async function prepare(files) {
    if (files["game.wasm"]) return initGame(files);
    const input = Object.fromEntries(Object.entries(files)
        .filter(([name]) => /\.(spx|xgo|json)$/.test(name))
        .map(([name, file]) => [name, new Uint8Array(file.content)]));
    const {image} = await Go.compileInWorker({
        loader: "/compiler/wasm_exec.js", wasm: "/compiler/ispx.wasm",
        entry: "ispx_build", args: [input], timeoutMs: 240000
    });
    return initGame({...files, "game.wasm": {content: image.buffer, lastModified: Date.now()}});
}
```

The worker calls the original synchronous build entry on sources.
After that worker terminates, the runtime's own build entry sees
`game.wasm` and prepares its local filesystem and session. Only this
runtime starts the game. The same editor can prepare another revision
using a fresh worker. This is an opt-in page integration. No external
host code, default build or web command changed.

### Chrome measurements

Tested on an Apple M5 in foreground Chrome 157 with the same external
revision and live input as in 5.9. The project cap was 90 FPS. Blank-page
requestAnimationFrame ran at about 60 Hz. The compiler and runtime Wasm
binaries were 114,738,290 and 54,199,454 bytes respectively. The runtime
advertised 1,240 method facts. The worker used these in place of its own
1,273 facts.

The edit test changed one literal in memory and restored the original
source in the same page. The two workers took
43.57 and 39.80 seconds and emitted different bytes. The restored
module ran for 30 seconds. The cold run started a new page from all
four original scripts and took 36.60 seconds in the worker. These
durations include worker startup, hosting, compilation and handoff.
All three measured runs loaded the 2,213,976-byte native module with
816 imports and the same SHA-256 as in 5.9. The saved run used an
archive without scripts and created no compiler worker.

| Input | Seconds | Updates | FPS | Low fixed s | Low sliding s | p95 ms | Max ms | GC count |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Edit and restore | 30.002 | 1801 | 60.03 | 59 | 59 | 17.35 | 25.66 | 18 |
| Cold source, first 30 s | 30.000 | 1800 | 60.00 | 60 | 59 | 17.03 | 27.87 | 19 |
| Saved | 30.002 | 1801 | 60.03 | 59 | 59 | 17.03 | 24.41 | 19 |

The runtime's allocation and GC counters and memory capacity were
unchanged across each worker call. The compiler reached 2,048 MiB of
linear capacity during the first edit. The cold runtime started at 27.7 MiB, reached
43.8 MiB after preparing the saved image and ended at 140.1 MiB.
This separates the heaps, but the two hosts coexist during compilation.
The worker's capacity does not measure physical memory returned to
the OS.

Script update counts matched browser frame callback counts in all
three windows. No interval exceeded 33.33 ms. The 5.9 source run
reached 562.35 ms. The minimum sliding count still fell below 60.

The edit and saved rows are complete foreground samples. Three cold
90-second runs stayed visible, but none retained verified focus for
the entire run. Each recorded 5,401 updates with no interval over
33.33 ms. The cold row uses the first 30 seconds of the third run,
with focus checked every second. It lost focus after 54.8 seconds.
A separate 30-second cold run also lost focus and is excluded.

## 5.12.1 and 5.12.2 · Profiling the browser compiler

Rebuild the static compiler archive with `bash build-host.sh --with-compiler`,
then rebuild the LLGo compiler host and runtime loader together. The C entry
point and Go driver must agree on the profile layout. See the [worker
API](../../../doc/design/wasm-modules.md#one-shot-browser-compiler-510).

The example below assumes an active dynamic runtime. Supply the same
`loader`, `wasm`, `entry` and `args` used by the application's build. Each
call creates a new worker. Keep the host, package metadata and files fixed.

```js
async function compare(options) {
    const rows = [];
    for (const optLevel of [2, 1, 0]) {
        const start = performance.now();
        const {image, stats} = await Go.compileInWorker({
            ...options, optLevel, profile: true, timeoutMs: 240000
        });
        rows.push({...stats, totalMs: performance.now() - start,
                   imageBytes: image.length});
    }
    console.table(rows);
}
```

Measure update frequency separately after loading each returned image.
The application should be in the foreground, with the same input sequence
and no other builds running. Compare both elapsed time and script updates.
The per-pass times exclude worker startup and message transfer.

The following initial smoke test used project 30746682, headless Chrome
on arm64 macOS and a development build of the compiler with reduced
optimization. Each row used an eight-second sand and water sample.
Other builds were active on this machine. These timings verify the
instrumentation under load. Do not use them to rank the levels.

| Level | IR s | Opt s | Codegen s | Asyncify s | Worker s | Bytes | FPS | p95 ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 0 | 21.92 | 0.73 | 35.06 | 78.52 | 140.73 | 3,548,254 | 41.92 | 24.86 |
| 1 | 21.37 | 20.37 | 47.89 | 30.24 | 124.48 | 2,223,274 | 40.39 | 28.20 |
| 2 | 11.33 | 27.74 | 27.38 | 30.99 | 100.28 | 2,213,976 | 49.49 | 24.22 |

## 5.12.3 through 5.12.6 · Code size and edit latency

For project 30746682, closed browser builds with caller tracking disabled
shared 1,016 promoted method bodies. LLVM definitions before optimization
fell from 5,588 to 4,572. In the same IR dump, static integer tables reduced
the initializer of the 6,000-element list from 12,308 to 330 lines. The
O2 module went from 2,213,976 to 2,006,846 bytes after both changes.

The runtime had 489 proven leaf exports. The module called 10 of them
through direct imports, out of 561 function imports. Excluding those
imports from Asyncify reduced the module to 1,997,164 bytes. The full
import list and signatures stayed unchanged. Calls to WaitNextFrame and
indirect calls still use suspension handling.

### Browser measurements

These are single runs of the actual 30746682 source archive in separate
headless Chrome sessions on the same arm64 Mac after all builds finished.
The compiler host used the regular LLGo -O1 build. The worker column spans
the complete compileInWorker promise. The IR column measures SSA to LLVM IR.
After drawing sand and water, the test checked pixels of both colors and
counted script updates for 30 seconds at O2 and 12 seconds at O1 and O0.
The p95 column measures intervals between updates.

| Level | IR s | Opt s | Codegen s | Asyncify s | Worker s | Bytes | FPS | p95 ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 0 | 8.49 | 0.31 | 8.28 | 17.45 | 36.22 | 2,594,863 | 60.01 | 17.57 |
| 1 | 8.18 | 4.69 | 9.18 | 7.59 | 31.43 | 2,006,431 | 59.99 | 17.76 |
| 2 | 8.29 | 10.93 | 11.61 | 7.04 | 39.65 | 1,997,164 | 60.00 | 17.59 |

The 5.11 reference worker took 47.22 seconds and produced 2,213,976 bytes
on the same input. O2 compiler linear memory capacity at handoff went from
2048.0 to 1252.1 MiB. This measures Wasm linear memory capacity, not RSS.
At O2 the slowest one-second bucket had 60 updates. The worst
interval was 28.55 ms. Neither the single-run timing nor an average FPS
is a guarantee of a specific frame rate.

### Incremental compilation

Using the same compiled compiler module and a fresh worker for each request,
the first opt-in O2 template build took 38.25 seconds after 100 ms to
prepare the compiler. Changing the first argument of `div(1.0, timer)` to
`2.0` took 358 ms. Restoring it took 338 ms. Both edits hit the cache.
The code section SHA-256 stayed constant, the full image hash changed on the
edit, and reverting exactly reproduced the first image. The restored image
ran at 59.99 updates per second over 12 seconds with sand and water.

A fresh Chrome process rebuilt the edited source with the same template
option and no cache. Its Wasm SHA-256 matched the incrementally edited
image. Both the fresh and restored games passed the sand and water test.

This measures the numeric edit path. In that mode a logic edit
requires full compilation. See [the supported edit forms](../../../doc/design/wasm-modules.md#reuse-generated-code-for-numeric-edits).

O1 had the lowest elapsed time in this comparison. O0 spent more time in
Asyncify and produced a larger module. O2 remains the default for callers
that have not selected a level. In this sample it used 224 MiB less linear
memory than O1 and produced the smallest image.

## 5.13 · Function edits in the browser

Pass [`incremental: "function"`](../../../doc/design/wasm-modules.md#recompile-changed-functions-513)
on every call. The numeric template option above remains available.
Rebuild the compiler archive and both loaders. The normal runtime still
receives a complete side module.

The following timings use the 30746682 source archive in headless Chrome
on macOS arm64. Each editing session used O2, one live runtime and a
single compiled compiler object across edits. Each call created a fresh
Worker. Times cover the entire `Go.compileInWorker` promise, from Worker
startup and XGo to receiving the complete game module. They exclude
initial compiler preparation, starting the game and rendering. The first build
took 39.75 s and produced 2,060,258 bytes, including
1,382 Wasm function bodies for 22 top-level Go functions and
methods plus closures, runtime glue and generated helpers.

| Change | Worker time (ms) | Go functions rebuilt | Wasm bodies changed |
| --- | ---: | ---: | ---: |
| Add a branch in `render_frame` | 503, 473, 485 | 1 | 1 |
| Restore `render_frame` | 421, 408, 412 | 1 | 1 |
| Invert a comparison in `tick_particles` | 1451 | 1 | 1 |
| Restore `tick_particles` | 1406 | 1 | 1 |
| Edit `detect_pen` and `render_frame` together | 499 | 2 | 2 |
| Submit identical source | 394 | 0 | 0 |

Each edit started from the original program. The image checker compared
body hashes and sections with the original version. Only the code section
changed for these logic edits. Reverting the source reproduced the full
original SHA-256. The particle loop contains nested closures. Its update
lowered the enclosing function and its closures, of which only
`main.(*Game).tick_particles$1$1` changed in the final Wasm.
The two-file test changed one comparison and reordered two drawing calls.

A second session compiled the particle change in 1169 ms, assembled
a 69,792-byte patch and ran the edited image.
Both the drawing and particle edits matched independent full builds
with the same editable settings byte for byte. Adding an integer field to
a sprite invalidated the layout and required 27.59 s for a full build.
The sub-second goal held for the drawing and two-file examples.
The particle edit exceeded the goal. In the second session, 462 ms went
to Asyncify and cleanup, 199 ms to LLVM optimization and 72 ms to Wasm
code generation. XGo took 212 ms. At O0 the particle body contained
private memory offsets and the edit fell back to a complete build.
Timings depend on the game, host, hardware and concurrent work.

The dynamic linker received exactly the bytes produced by the worker.
With sand and water visible on the canvas, the restored game averaged
60.00 script updates per second over 30 seconds. The modified particle
loop averaged 60.00 over another 30 seconds. Its p95 update interval was
17.56 ms and its maximum was 23.79 ms. The probe counts the script's
per-loop key query, independent of display presentation.

### First build cost

A separate 30.63 s O2 cold build in the layout test spent 7.52 s lowering
SSA to LLVM IR, 7.15 s optimizing it, 7.81 s emitting Wasm, 0.033 s linking
and 6.73 s in Asyncify and cleanup. The remaining time includes Worker
startup, XGo, checking, SSA construction, verification and handoff.

For the same generated Go input, a desktop LLVM IR inspection with all 53
editable symbols kept as roots found 4,572 initial definitions. Running
`globaldce` alone left 1,377 definitions. The number of reflection bridges
(`$c` and `$m`) fell from 3,186 to 2. The current browser pipeline already
runs this pass. Avoiding emission of unreachable bridge bodies earlier
could reduce lowering work. That would leave a separate cost in the method
wrappers for embedded Go types. Of the 1,319 other main-package methods,
1,291 referenced SPX calls. Their retention must take account of interface
dispatch and reflection, including callbacks used only by the host.

In the browser artifact, the 53 source functions and closures occupied
119,151 bytes of the 1,862,706-byte code section (6.4 percent). This is a
size breakdown. It does not predict how much compile time can be saved.

## 5.14.1 and 5.14.2 · First compilation of a dynamic Wasm module

The compiler now imports known type descriptors before traversing their
method graphs. It also avoids unnecessary receiver spills and shares
compatible method table entries. See the [dynamic module design](../../../doc/design/wasm-modules.md#cold-compilation-of-dynamic-modules-514)
for the ABI checks.

### Project 30746682

With the same source archive, GoJS runtime, O2 and no incremental cache,
the compiler emitted 1,375 LLVM definitions instead of 4,572. The optimized
module retained 823 instead of 1,375. The linked and transformed game went
from 1,997,164 to 833,406 bytes. The two images have the same set of 816
import and eight export names and kinds. Inspection of the generated LLVM
IR showed two reflection bridges instead of 3,186 before dead code removal.

Each run used a fresh headless Chrome 159 profile on an Apple M5.
Worker time includes loading the compiler from a local URL and returning
the module to the host. First update is measured from Start. After
drawing sand and water, the test checked for both colors before and after
a 30-second interval. It counted one Z-key query per game loop and one
OnEngineUpdate dispatch per engine update. Neither counter measures screen
presentation. The original 5.13 sample did not instrument engine updates.

| Build and run | Worker s | First update s | Script FPS | Engine FPS | Script p95 ms | Slowest second |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 5.13 reference | 39.07 | 42.34 | 60.00 | — | 17.52 | 59 |
| 5.14 A1 | 17.22 | 20.61 | 51.26 | 51.43 | 20.67 | 48 |
| 5.14 A2 | 17.14 | 20.61 | 53.65 | 53.75 | 21.09 | 49 |
| 5.14 A3 | 17.53 | 20.98 | 53.20 | 53.50 | 24.34 | 36 |
| 5.14 B1 | 23.95 | 27.35 | 46.17 | 46.80 | 27.58 | 36 |
| 5.14 B2 | 26.00 | 29.82 | 52.65 | 52.88 | 26.28 | 35 |
| 5.14 B3 | 26.05 | 29.81 | 45.08 | 45.82 | 29.68 | 35 |

Batch A overlapped with cross-target ABI tests. Batch B began after the
tests exited and a 40-second pause. All six runs generated the same
SHA-256 and the runtime received and linked those exact bytes. Their
median Worker time was 20.74 seconds. Three met the 18-second compile
target. None sustained 60 script updates per second. System load varied,
so the timings alone cannot identify the cause of the frame rate changes.

A subsequent back-to-back comparison used the same instrumentation for
both builds. The 5.13 run took 43.95 s to compile and 47.33 s to first
update, with 45.34 script and 45.71 engine updates/s. The 5.14 run took
23.10 s and 26.56 s respectively, with 44.04 script and 44.77 engine
updates/s. Including the extra 5.14 run, three of seven compiles met
the target and the median was 23.10 s. There was no demonstrated FPS
improvement.

In a separate editable session, changing a drawing branch took 458 ms
and changing a particle comparison took 1,297 ms. Each edit changed a
single Wasm body, and reverting the source reproduced the original hash.
The drawing edit matched an independent editable build byte for byte.
