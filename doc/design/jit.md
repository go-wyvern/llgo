# Native JIT execution for LLGo

This proposal starts with one complete Go program per process on Darwin/arm64.
The first user-facing milestone is an opt-in `llgo run -jit hello.go`. Script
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
the main package and linker arguments outside the supported `-Ldir` and
`-lname` forms. Use only trusted test programs.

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
