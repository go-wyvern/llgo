# Native JIT execution for LLGo

This proposal starts with one complete Go program per process on Darwin/arm64.
The planned general-purpose CLI is an opt-in `llgo run -jit hello.go`. Script
statements come next. A persistent REPL has a different lifetime for code,
types and globals and will need its own design.

## Stage 1 runner

The [internal runner](../../internal/jit/runner/main.cpp) works independently
of the Go frontend. The pinned Go bindings expose MCJIT, so the native helper
uses the LLVM 23 ORC C++ API directly. This also keeps the compiler's Go
runtime out of the JIT process. The default `llgo` binary does not build or
invoke the helper. The `-jit` and `-e` flags remain proposals.

On Darwin/arm64, select LLVM 23 with `LLVM_CONFIG` or put its `llvm-config`
on PATH. Run these commands from the repository root.

```sh
go test -count=1 -v ./internal/jit
work=$(mktemp -d)
sh internal/jit/runner/build.sh "$work/llgo-jit"
echo 'define i32 @main(i32, ptr) { ret i32 42 }' | "$work/llgo-jit" -- demo
echo "$?"  # 42 is the program's return value
```

[Program.Command](../../internal/jit/command.go) sends trusted LLVM IR or
bitcode over stdin. The runner accepts a single module defining a C entry.
Archive paths precede `--`, followed by the program name and its arguments.
The runner calls the entry and propagates its exit status. Loader failures
report a diagnostic on stderr and exit with 1.

## Stage 2 compiler integration

[build.RunJIT](../../internal/build/jit.go) runs one main package in a
separate process on Darwin/arm64. It uses the normal package loader and
dependency cache with PCLN disabled. The build regenerates the main package
on each run and shares entry generation with AOT. It skips native object
emission for both modules and never invokes the executable linker.

The compiler sends entry bitcode followed by main bitcode. `--entry-size=N`
gives the split point in bytes. ORC searches native archives in link order
and loads the Darwin runtime libraries supplied through `--dylib=path`.
The build script selects the ORC runtime archive from LLVM 23 for Mach-O
thread-local storage. Keep that LLVM installation available to the runner.

Run the integration test from the checkout with LLVM 23 on PATH.

```sh
LLGO_ROOT="$PWD" go test -count=1 -v ./internal/build -run '^TestJIT'
```

The test compares initialization and output with AOT, checks cold and warm
dependency caches, edits the main source and inspects the build trace for
unexpected native links. It also runs a single file importing `fmt` and
rejects an unresolved import.

This experiment consumes stdin for bitcode. It rejects native objects in
the main package and linker arguments outside the supported `-Ldir`, `-lname`,
default cgo flags and Darwin CoreFoundation and Security frameworks. Use only trusted test programs.

## Stage 3 runtime lifetime

BDWGC discovers native image globals through the system loader. JITLink
allocations need explicit registration. The [root tracker](../../internal/jit/runner/gc_roots.h)
observes the program's JITDylib, including the entry, main package, runtime
and every dependency archive member that ORC extracts. It records final
addresses after fixups and accepts the ranges only after successful emission.
It coalesces adjacent and overlapping writable data ranges and skips
temporary storage, executable sections and Mach-O `__TEXT` metadata.

When the program needs the runtime, the compiler passes its allocation-free
`InitGC` symbol via `--gc-init`. The runner calls it once on the main thread
before `GC_add_roots` can start the collector. It publishes all ready ranges
before ORC constructors or Go package initialization. Later materializations
register their ranges as they finish. The runner uses native Mach-O TLS for
both generated IR and the compiled archives.

The runner retains the JIT through process exit. Goroutines and exit handlers
can still use its code and data after main returns. BDWGC may merge adjacent
roots, so the runner leaves their removal and memory reclamation to process
exit. This lifetime assumes one program per process. A persistent session
would need a separate unloading protocol.

Run the native and Go runtime regressions on Darwin/arm64 with LLVM 23.

```sh
LLGO_ROOT="$PWD" go test -count=1 ./internal/jit ./internal/build -run '^(TestRunner|TestJITRuntime)$'
```

The tests check root registration before constructors, access from an exit
handler and pointers held only in main and dependency globals after the
producer goroutine exits. They also exercise forced collections, allocation
churn, TLS isolation, closures, channels, interface calls, deferred recovery
and an unrecovered panic with exit status 2.

## Stage 3.5 embedding and saved IR

The experimental [jit package](../../jit/jit.go) builds one in-memory Go
main file in a module directory. Build the runner as in stage 1, put it on
PATH, and set `LLGO_ROOT` to this checkout when embedding the compiler.

```go
func run(source []byte) (int, error) {
    ctx := jit.NewContext()
    p, err := ctx.Build("main.go", source)
    if err != nil {
        return -1, err
    }
    defer p.Close()
    if err := p.Save("program.llgo"); err != nil {
        return -1, err
    }
    return p.Run()
}
```

- Set `ctx.Dir`, `Runner`, `Stdin`, `Stdout` and `Stderr` before building.
  The loader stages the source in a private temporary directory. Imported
  packages use the normal LLGo dependency cache.
- Use `ctx.Load("program.llgo")` or `llgo-jit --image program.llgo -- demo arg`
  for replay. The latter requires the runner's LLVM and GC libraries. The
  guest can read stdin. The runner validates the file on every launch.
- One program supports sequential calls to `Run` and `RunContext`.
  `Shutdown` cancels and waits for the current child. A subsequent run gets
  fresh initializers, GC roots and globals. `Close` also removes temporary
  images. An uncaught panic writes a diagnostic to stderr and returns status
  2 and an exit error.
- Put typed host functions and callback APIs in an imported Go package
  compiled by LLGo. Objects and closures stay in the guest's LLGo runtime.
  The outer Go caller manages the process and I/O. A native host such as
  Godot communicates through a C ABI.

### Build a native SPX release

Use Darwin/arm64, LLVM 23 with static libraries, Clang, LLD, pkg-config,
BDWGC and static zstd. The following example uses an installed SPX v4.0.4
module and its matching engine and adjacent `.pck`. A checkout also works.
Use the runtime version in that checkout's `internal/release/runtime.lock.json`.

```sh
export LLGO_ROOT="$PWD"
export PATH="$(brew --prefix llvm@23)/bin:$(brew --prefix lld@23)/bin:$PATH"
export LLVM_CONFIG="$(command -v llvm-config)"
export LLGO_SPX_ROOT="$(go env GOMODCACHE)/github.com/goplus/spx/v4@v4.0.4"
export LLGO_SPX_ENGINE="$(go env GOPATH)/bin/gdspxrt4.0.4"
game="$LLGO_SPX_ROOT/tutorial/00-Hello"
go build -o /tmp/llgo-spx ./cmd/llgo-spx
/tmp/llgo-spx -spx "$LLGO_SPX_ROOT" -engine "$LLGO_SPX_ENGINE" -o release "$game"
(cd release && ./gdspxrt --path .)
```

Ship the **whole directory**, including `.godot/extension_list.cfg`.
The packer requires a new destination and copies the project's `assets/`,
the engine, its pack, the project template and a native extension with
LLVM linked in. Keep `libgc.dylib` and `liborc_rt_osx.a` beside the
extension. The directory can move and run without a Go installation, SPX
sources, an LLGo cache or a separate LLVM installation. Signing, distribution
licenses and notarization are left to the application publisher.

To change only the game script, regenerate the image and relaunch the
engine. Rebuild the complete directory when assets or the host change.

```sh
/tmp/llgo-spx -spx "$LLGO_SPX_ROOT" -o release/lib/game.llgo "$game"
(cd release && ./gdspxrt --path .)
```

The [frontend](../../cmd/llgo-spx/_frontend/main.go) runs with the SPX
module's own dependencies and uses the same XGo translation as `ispx.BuildFS`.
ixgo is involved only during source translation. Each `game.llgo` contains
the generated entry and main LLVM bitcode, the ordered native dependency
archives (including SPX and the standard library), GC metadata and library
names. ORC still generates machine code and links it on startup. Reusing
the image skips XGo, type checking, SSA, lowering and dependency builds.

Godot calls the extension's `gdspx_init`. The extension validates the guest
export, initializes LLGo once and forwards the resolver, library and callback
table to SPX. SPX calls `main.main` at scene initialization. The extension
keeps code, callback targets and roots alive for the engine process. Restart
the process to load a different image. This path targets native SPX only.
See the [Web release path](#build-an-spx-web-release) for browsers.

The [writer](../../internal/jit/image.go) and [reader](../../internal/jit/runner/image.h)
share a versioned, target-specific format. The checksum detects corruption.
Only load trusted native images. They can contain readable strings and source
paths. Keep the runtime, image and LLGo build compatible.

Run the regression suite with the same environment. The Godot smoke test
uses a temporary project, deletes its source, moves the release directory,
then checks a startup callback, a later frame and a clean exit. It skips
when the two SPX environment variables are absent.

```sh
go test -count=1 ./jit ./internal/jit ./cmd/llgo-spx
```

### Build an SPX Web release

The Web path shares the stage 3.5 XGo frontend. It can ship a game before
the native single-file and scripting milestones. A trusted build host runs
the frontend with the SPX checkout's ixgo/xgobuild dependencies. LLGo
compiles the generated Go, the SPX runtime and the JavaScript bridge together
for `GOOS=js GOARCH=wasm`. The browser executes WebAssembly. It never loads
Darwin ORC images or runs the ixgo interpreter.

Use an unpacked SPX 4.0.4 Web template (the directory with `index.html`,
`runner.html`, `lab/` and `engine.wasm`), its matching SPX source, LLVM 23,
Emscripten 6.0.8 and [LLGo Binaryen](../../.github/actions/setup-binaryen/action.yml).
Set `WASMOPT` to the pinned wasm-opt executable and use the same Binaryen
installation in Emscripten. From the LLGo root run

```sh
export LLGO_ROOT="$PWD"
export LLGO_SPX_ROOT=/path/to/spx
go build -o /tmp/llgo ./cmd/llgo
go build -o /tmp/llgo-spx ./cmd/llgo-spx
/tmp/llgo-spx -spx "$LLGO_SPX_ROOT" -llgo /tmp/llgo \
  -web /path/to/spx_web -o web-release "$LLGO_SPX_ROOT/tutorial/02-Dragon"
go test -count=1 ./cmd/llgo-spx
```

Serve the new directory at the origin root with the SPX Web server. Serve
`.wasm` as `application/wasm` and keep the template's isolation headers.
Use Start, Stop and Start again to check re-entry. The optional tests above
exercise the browser import graph and list semantics with real SPX sources.

* [The packer](../../cmd/llgo-spx/web.go) stages an isolated SPX module.
  It retains the JS bridge, memory filesystem and input session. The
  [compiled ispx implementation](../../cmd/llgo-spx/_web/ispx.go) mounts
  the JS resource map on Build, invokes the registered game entry on Run,
  and requests engine exit on Shutdown. The original checkout is untouched.
* The loader emitted with `ispx.wasm` is installed as `go.wasm.exec.js`.
  Deploy both files and the matching `game.zip` together. The ZIP contains
  assets and optional builder metadata. Rebuild on script changes. Never
  substitute another project's ZIP to switch scripts.
* The Web optimizer targets SPX 4.0.4. It recognizes the generated
  procedure that only stops itself and direct list queries with known
  receiver types. Ambiguous cases keep their original calls. Unrecognized
  syntax and compilation errors never fall back to an interpreter.
* The Web command sets `-O3 -pclntab=none` and opts into
  `llgo.wasm.fibercache`. With the single-worker linear Wasm GC this keeps
  up to four cleared, rooted pairs of default Fiber and Asyncify stacks
  (1 MiB total on wasm32). Larger and custom-size stacks bypass reuse.
  Normal builds and multi-worker targets keep their existing behavior.
* Measure application updates separately from engine frames and browser
  refresh callbacks. Script scheduling and hidden monitor dispatch in SPX
  can dominate execution even after bytecode interpretation is eliminated.

A subsequent dynamic workflow can compile changed sources on a trusted
host, cache the Wasm and JS pair by project and toolchain, then stop and
replace the running instance. Compiling arbitrary source inside the browser
would also need a browser-hosted frontend and code generator. The native
command line milestones do not implement that workflow.

## Execution model

Keep the existing frontend, Go SSA, LLVM lowering and default AOT commands.
Use LLVM ORC LLJIT in a separate native runner. The runner can exit with the
program, including on `os.Exit` or an unrecovered panic. It runs trusted code
with the caller's permissions.

```text
Go source -> package loading -> SSA -> LLGo lowering and target ABI
                                          |
                 +------------------------+------------------------+
                 |                                                 |
        main package bitcode                           native dependency archives
        generated entry bitcode                        runtime and host libraries
                 |                                                 |
                 +--------------------- ORC -----------------------+
                                         |
                                  main(argc, argv)
```

- In [the build driver](../../internal/build/build.go), capture the main
  package after `compilePackageModule` finishes ABI lowering and applies the
  target baseline, before native object emission. `ModuleHook` runs too early.
  `ModeGen` skips inputs needed for native linking. Neither provides a complete
  executable program.
- Reuse `planMainLink` and [genMainModule](../../internal/build/main_module.go)
  for dependency order, ABI tables, runtime setup and package initializers.
  Split entry generation from object emission. Call the generated C entry
  exactly once. Calling `main.main` directly would bypass initialization.
- Pass owned bitcode, ordered archive paths and resolved native dependencies
  to the runner. Keep temporary inputs alive until the runner finishes.
  A cache hit must supply the main code or trigger regeneration. Reuse
  dependency archives without also loading a second copy of the main package.
- Branch before the external executable link and file-based PCLN finalization.
  Start with PCLN disabled in the experiment. Preserve the existing AOT path,
  cache keys and flags. Report unsupported inputs without falling back to AOT.

## Implementation milestones

Each step should land with its own checks. Steps 1–3 are internal experiments.
Expose the flag only once the runtime checks pass.

1. **Prove the runner on LLVM 23.** Match the [checkout toolchain](../../CONTRIBUTING.md#build-dependencies)
   and check the pinned LLVM bindings. Run an in-memory module that calls
   a function from a native archive and returns 42. Verify a missing symbol
   produces a useful diagnostic and a nonzero status. Keep this test
   independent of the LLGo frontend. Ordinary AOT builds must still work.
2. **Run one LLGo program.** Feed post-ABI main and entry bitcode plus native
   dependencies into the runner. Compare a program with `init` and `println`
   against AOT on cold and warm caches. Check that `init` runs once before
   `main`, an edited source changes the result, and no final executable is
   linked. Exercise both valid and unresolved imports.
3. **Validate runtime lifetimes.** Register GC roots for writable JIT data
   in the script, dependencies and runtime, including loaded archive members,
   before their initializers can allocate. Keep code and data live through
   process exit. Test pointers held only in package globals across forced
   collections and allocation churn. Cover TLS, goroutines, channels,
   closures, interfaces, `defer`, `panic/recover`, and uncaught panic exit.
   - **Stage 3.5** adds the embedding API, native SPX callbacks and reusable
     IR images. Verify replay in a relocated, source-free game directory.
4. **Expose single-file execution.** Wire `llgo run -jit file.go [args...]`
   through [run](../../cmd/internal/run/run.go) and the existing
   [process runner](../../internal/build/run.go). Verify `fmt`, `os.Args`,
   stdin, separate stdout and stderr, working directory, environment,
   `os.Exit(7)` and timeout cleanup. Reject unsupported targets, explicit
   incompatible PCLN modes, LTO, user cgo and execution wrappers with clear
   diagnostics. Include an opt-in JIT CI test and an unchanged AOT control.
5. **Add script syntax.** Start with `llgo run -jit -e 'println(6 * 7)'`.
   Wrap statements in an implicit main package before type checking. Test
   output 42, source positions on errors and argument forwarding. Keep normal
   Go files unchanged. Decide file suffix, imports and shebang handling
   separately before adding script files.
6. **Measure and expand.** Time loading, SSA, lowering, cache reads, ORC
   compilation, native linking and time to first output separately. Compare
   cold and warm runs of `println` and `fmt` against AOT at matching settings.
   Report medians and toolchain versions. Use those results to prioritize
   caching. Qualify Linux/amd64 and design JIT address-to-source mapping
   before claiming portable execution or full stack traces.

## Regressions from the earlier prototype

A local Darwin/arm64 experiment used LLVM 22, `lli`, JITLink and the ORC
runtime with PCLN disabled. Reproduce these cases on LLVM 23 before relying
on them. The experiment used temporary IR edits and covered only main-package
globals.

- The entry's weak `runtime.init` and `syscall.init` stubs collided with
  definitions pulled from archives. The JIT entry now declares the
  initializers supplied by the package graph and keeps fallback stubs for
  missing definitions.
- [Darwin argument handling](../../runtime/internal/lib/runtime/link_darwin_llgo.go)
  reads the environment and Apple vectors after `argv`. Give the runner a
  valid startup layout or an explicit runtime adapter. Test empty and
  nonempty arguments and `os.Executable`.
- A goroutine stored a heap object in a global and exited. The object lost
  its value after forced GC until the global was registered with
  [BDWGC](../../runtime/internal/clite/bdwgc/bdwgc.go). The stage 3 regression
  covers both main and dependency globals on cold and warm caches.

A later REPL proposal should specify incremental type checking, declaration
identity, one-time initialization, variable persistence and what happens to
old closures and running goroutines after a redefinition. Keep modules loaded
until their references and GC roots can be retired safely.
