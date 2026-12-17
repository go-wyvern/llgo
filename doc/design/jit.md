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
  The outer Go caller manages the process and I/O.

### Native library images

Use `jit.Context.BuildLibrary(name string, source []byte, output string) error`
when a native application owns the process and calls the guest through a
C ABI. Pass a base filename ending in `.go`, supply the main file as bytes
and set `Dir` to the module that provides its imports. The compiler writes
a library image to `output`. The command-line runner rejects library images.

```go
func buildLibrary(dir string, source []byte) error {
    ctx := jit.NewContext()
    ctx.Dir = dir
    return ctx.BuildLibrary("main.go", source, "library.llgo")
}
```

Build [loader.cpp](../../jit/native/loader.cpp) with LLVM 23 and include
[jit/native/loader.h](../../jit/native/loader.h) in the C++ host. Place
`liborc_rt_osx.a` and `libgc.dylib` next to the library image on Darwin.
Call `llgo::loadLibrary(path, argc, argv, validate)` with the original
process arguments and a `ValidateEntry` callback.

The loader passes the entry module to `validate` before running guest
code. The callback must check that each required export has a definition,
external linkage, the C calling convention and the signature the host
expects. Return an LLVM error on a mismatch. After validation the generated
startup code initializes the LLGo runtime and packages without calling
`main.main`. Use the returned `LLJIT` instance to look up and call the
validated exports.

Call `loadLibrary` only once per process. The JIT keeps code, callbacks
and GC roots alive until process exit. Start a new process to load a
different image. Use `Context.Build` and `Program.Run` for a standalone
program that needs a fresh child process on each run.

### Image format and replay

The [writer](../../internal/jit/image.go) and [reader](../../internal/jit/runner/image.h)
share a versioned, target-specific format. Each `.llgo` image contains the
entry and main LLVM bitcode, ordered native dependency archives, GC metadata
and shared library names. Replay skips package loading, type checking, SSA,
lowering and dependency builds. ORC still generates machine code and links
it on startup.

The checksum detects corruption. Only load trusted images. They can contain
readable strings and source paths. Keep the runtime, image and LLGo build
compatible. Run the regression suite on Darwin/arm64 with LLVM 23.

```sh
LLGO_ROOT="$PWD" go test -count=1 ./jit ./internal/jit
```

## Stage 3.7.2 script lifecycle

The [interp package](../../interp/interp.go) provides a single-file API for
trusted Go programs. To execute a program on Darwin/arm64, build the runner
from stage 1, set `LLGO_ROOT` to the LLGo checkout and put `llgo-jit` on PATH.
Use a Go host with cgo enabled. Set `Context.Dir` to the module directory for
the script's imports and working directory.

```go
package main

import (
    "fmt"
    "log"

    "github.com/xgo-dev/llgo/interp"
)

func main() {
    ctx := interp.NewContext(interp.SupportMultipleInterp | interp.EnableCachedReg)
    pkg, err := ctx.LoadFile("main.go", `package main
import ("fmt"; "os")
func main() { fmt.Println(os.Args[0], os.Args[1]) }
`)
    if err != nil {
        log.Fatal(err)
    }
    script, err := ctx.NewInterp(pkg)
    if err != nil {
        log.Fatal(err)
    }
    defer script.UnsafeRelease()
    code, err := ctx.RunInterp(script, "demo", []string{"hello"})
    fmt.Println(code, err)
}
```

- `LoadFile` snapshots a string, byte slice, buffer, reader or file on disk.
  It parses the file and checks for a main entry. Its result is an opaque
  `*interp.Package`. Existing SSA transforms cannot be applied to it.
- `NewInterp` resolves imports, checks types and builds a temporary executable
  image using LLGo. Initializers run on `RunInterp`. A context can hold
  several independent instances. Native runs start with fresh globals.
  `SupportMultipleInterp` and `EnableCachedReg` are compatibility hints.
- `RunInterp` supplies the program name and arguments to the guest. An
  explicit `os.Exit(n)` returns `(n, nil)`. The runtime reports the signed
  value separately so even `os.Exit(2)` is distinguishable from an unhandled
  panic, which returns status 2 with an error. Standard output and error
  are available on `Context`.
- Set `Context.RunContext` to control execution. `Abort` stops the active
  runner and permits another run. `Close` stops the runner and disposes of
  the image. `UnsafeRelease` discards the cleanup error. For a single run,
  use `ctx.RunFile("main.go", source, args)` to manage cleanup automatically.
- On JS/Wasm the portable frontend can load source and register packages
  without native LLVM dependencies. `NewInterp` and `CompileIR` return
  errors matching `interp.ErrUnsupported`. See stage 3.7.4 for `RunIR`.

### Compile once and run a saved image

`CompileIR(filename string, source []byte) ([]byte, error)` accepts one Go
main file and by default returns the native image from stage 3.5. It runs
neither package initializers nor main. The caller owns the bytes and can
pass them straight to `RunIR` or store them as a binary `.llgo` file.

```go
func build(dir string, source []byte) error {
    ctx := interp.NewContext()
    ctx.Dir = dir
    ir, err := ctx.CompileIR("main.go", source)
    if err != nil {
        return err
    }
    return os.WriteFile("game.llgo", ir, 0644)
}

// This can run in a different process without the source or Go module.
func run() (int, error) {
    ir, err := os.ReadFile("game.llgo")
    if err != nil {
        return -1, err
    }
    return interp.NewContext().RunIR(ir)
}
```

`RunIR(ir []byte) (int, error)` starts a fresh guest on every call with
`os.Args` set to `[]string{"main.go"}`. It honors the context's working
directory, streams, runner and cancellation, with the same exit handling
as `RunInterp`. Use the instance API above for custom arguments.

Only run trusted images. The native backend stages the bytes in a private
temporary file for the runner to map and removes it after the run. It needs
a compatible Darwin/arm64 runner and its LLVM 23 and GC libraries. Replay
skips the Go frontend and dependency builds. ORC still compiles and links
the embedded bitcode on startup.

## Stage 3.7.3 host packages

Use [`Context.RegisterPackage`](../../interp/host.go) before compiling the
script. A package belongs to one context. The following program runs a host
closure, calls back into the script and prints `42` from the host.

```go
package main

import (
    "fmt"
    "log"

    "github.com/xgo-dev/llgo/interp"
)

func main() {
    ctx := interp.NewContext()
    total := 0
    err := ctx.RegisterPackage(interp.HostPackage{
        Path: "example.org/counter", Name: "counter",
        Funcs: map[string]any{
            "Apply": func(n int, f func(int) int) { total += f(n) },
        },
    })
    if err != nil {
        log.Fatal(err)
    }
    ir, err := ctx.CompileIR("main.go", []byte(`package main
import "example.org/counter"
func main() { counter.Apply(21, func(n int) int { return n * 2 }) }
`))
    if err != nil {
        log.Fatal(err)
    }
    if code, err := ctx.RunIR(ir); err != nil || code != 0 {
        log.Fatalf("guest exited with %d (%v)", code, err)
    }
    fmt.Println(total)
}
```

### Building and replaying

- `Path` is the import path and `Name` the Go package name. Use a unique
  import path suitable for a Go module. Registration rejects duplicate paths
  and unsupported signatures. It snapshots the source and function map.
- `Funcs` supplies exported functions in the Go host. The compiler generates
  typed declarations and call adapters. The image contains their names and
  signatures. Function addresses and captured host state stay in the host.
- `Source` optionally supplies a complete Go file in the same package. Use it
  for guest types, methods, constants, variables and helpers. These compile
  into the image and can call functions from `Funcs`. A package can also
  contain only source. The compiler stages packages as temporary modules
  in a private Go workspace, using the caller's modules and local replacements.
  It uses module resolution even when the caller has a vendor directory.
- A new context running saved bytes registers the required `Funcs` again
  with the same import paths, function names and signatures. It may use new
  implementations and omit `Source`. Each call checks the binding before
  invoking it. A missing or incompatible binding fails the run. There is no
  preflight of unused functions. Earlier calls can already have taken effect.
- `LoadInterp` and `NewInterp` capture bindings at preparation time.
  `RunFile` and `RunPkg` use the same registration mechanism.

### Native call boundary

The Darwin/arm64 runner and host exchange values through two private pipes
per run. Standard streams and the explicit exit channel remain independent.
Only use trusted scripts and hosts.

- Supported values are built-in booleans, signed and unsigned integers
  excluding `uintptr`, floats, strings and `[]byte`. The last return value
  may be `error`. Errors cross as messages and slices are copied. Each
  encoded request or response is limited to 16 MiB.
- A host function can take an unnamed script function with these value
  types as an argument. Call it synchronously, one callback at a time,
  before the host function returns. A callback may call another host
  function. Retaining a callback past its call is invalid.
- Variadic functions, named host types, arbitrary interfaces and pointers
  cannot cross this boundary. A host panic fails the run. Cancellation
  stops the guest. The host must arrange for its own blocking functions
  to return, for example by capturing `Context.RunContext` in a closure.
- Every host call incurs a process round trip. Keep hot loops, shared
  objects and long-lived event handlers in guest code, or batch work in a
  single host call.

See [the native integration tests](../../interp/host_native_test.go) for
saved-image rebinding, nested callbacks, shutdown and concurrent callers.

## Stage 3.7.4 browser images

A Go host compiled for `js/wasm` can execute a trusted release image with
`ctx.RunIR(ir)`. The page supplies the bytes. No compiler, Go module,
temporary files, native runner, pipes or shared memory are needed at run
time. The browser creates a fresh WebAssembly instance on each call.

### Build once on a development machine

Use a cgo build of the embedding program with LLGo, LLVM and the normal
LLGo GoJS toolchain (Emscripten and the LLGo version of Binaryen) installed.
Set `LLGO_ROOT` to the checkout. Keep the target selection on the context.
The build program itself runs on the development machine.

```go
func counter(add func(int) int) interp.HostPackage {
    return interp.HostPackage{
        Path: "example.org/counter", Name: "counter",
        Funcs: map[string]any{"Add": add},
    }
}

func build(source []byte) error {
    ctx := interp.NewContext()
    ctx.Target = interp.TargetJSWasm
    // Only the signature is needed to generate the guest adapter.
    if err := ctx.RegisterPackage(counter(func(int) int { return 0 })); err != nil {
        return err
    }
    ir, err := ctx.CompileIR("main.go", source)
    if err != nil {
        return err
    }
    return os.WriteFile("game.llgo", ir, 0644)
}
```

For example, the script can call `counter.Add(41)` after importing
`"example.org/counter"`. Set `ctx.Dir` to resolve any local dependencies.
LLGo compiles the script and registered guest source for GoJS (J32).

### Replay in a Wasm host

```go
func run(ir []byte) (int, error) {
    ctx := interp.NewContext()
    if err := ctx.RegisterPackage(counter(func(n int) int { return n + 1 })); err != nil {
        return -1, err
    }
    return ctx.RunIR(ir)
}
```

Load the image from an embedded byte slice or copy a JavaScript
`Uint8Array` with `js.CopyBytesToGo`. Start the outer Wasm host with
its own loader as usual. If launching from a `js.FuncOf` handler, start
`run` in a goroutine and return control to the event loop. Module startup
is asynchronous. The registered host functions and callbacks themselves
are synchronous and must avoid waiting for asynchronous JavaScript events.

The [browser test](../../interp/browser_test.go) builds both sides with
LLGo and runs the [host](../../interp/testdata/webhost/main.go) in Node.
With the toolchain on PATH, run `go test ./interp -run '^TestBrowserIR$' -count=1`.

### Compatibility and trust

- The target determines the image format. The default native `LLGOIR01`
  image contains native archives and LLVM bitcode. Rebuild from source
  with `TargetJSWasm` to produce a browser `LLGOWM01` image. It contains
  a Wasm module, its matching JavaScript factory and a SHA-256 checksum.
  The browser still compiles and instantiates WebAssembly at load time.
- Only load images you trust as page code. The checksum detects corruption
  and provides no authentication. The [launcher](../../interp/run.js)
  uses the JavaScript `Function` constructor and WebAssembly compilation.
  A content security policy that blocks either operation prevents replay.
- Each instance has its own host bindings. Calls and nested callbacks
  exchange copied values through synchronous JavaScript functions and
  `Uint8Array` buffers. New contexts can bind different implementations to
  the same image. Stage 3.7.5 extends the value and lifetime rules.
- `RunContext` can cancel startup or a suspended guest. Synchronous CPU-bound
  Wasm can block the event loop until it yields. The host should provide its
  own isolation for long-running code. Browser replay does not implement
  in-browser source compilation or shared Go pointers.

## Stage 3.7.5 browser objects and events

The image API stays the same. Register a matching `HostPackage` before
`CompileIR` on the build machine and before `RunIR` in the browser. Use
`Objects` for opaque host pointers and their permitted methods. A binding
that accepts callbacks and returns a single `func()` subscribes those
callbacks for later events. The result lets the script unsubscribe.

### Host

Here is a counter with one listener. The browser's frame handler can call
`c.tick(c)` whenever `c.tick != nil`. Keep the counter local to the run.

```go
type counter struct {
    n    int
    tick func(*counter)
}

func (c *counter) Add(n int) int {
    c.n += n
    return c.n
}

func (c *counter) OnTick(f func(*counter)) func() {
    c.tick = f
    return func() { c.tick = nil }
}

func counters(c *counter) interp.HostPackage {
    return interp.HostPackage{
        Path: "example.org/counters", Name: "counters",
        Funcs: map[string]any{
            "Current": func() *counter { return c },
        },
        Objects: map[string]interp.HostObject{
            "Counter": {
                Type: reflect.TypeFor[*counter](),
                Methods: map[string]any{
                    "Add":    (*counter).Add,
                    "OnTick": (*counter).OnTick,
                },
            },
        },
    }
}
```

### Script

```go
package main

import "example.org/counters"

func main() {
    c := counters.Current()
    done := make(chan struct{})
    off := c.OnTick(func(p *counters.Counter) {
        if p == c && p.Add(1) == 3 {
            close(done)
        }
    })
    <-done
    off()
}
```

- The build and replay hosts may use different named structs. The public
  object names, method names and signatures must match. A method binding
  takes the receiver as its first parameter. A function or callback can
  take or return pointers to objects registered in the same package.
- Only numeric handles cross the two Wasm heaps. The host checks the
  expected pointer type. Within a run, repeated references to the same
  pointer compare equal in the script and nil stays nil. The proxy exposes
  no host fields. Obtain objects from bindings or callbacks. The bridge
  keeps each distinct object alive until the run ends.
- Keep `main` alive to receive events. The guest can park on a channel
  while the JS event loop runs. By default, a callback runs synchronously and
  can call host methods, return values or unsubscribe itself. Return
  promptly to let the browser deliver the next event. Other callback
  parameters retain the call-scoped lifetime described in 3.7.3.
- Calling `off` repeatedly is safe. On return, panic, explicit exit or
  `RunContext` cancellation, `RunIR` revokes outstanding subscriptions and
  invokes each remaining non-nil cleanup function once. A queued call to
  a revoked handler returns zero values. A failed event callback reports
  an error through `RunIR`.
- Native execution still uses the 3.7.3 bindings. This extension requires
  `TargetJSWasm` at build time and a js/wasm host for replay.

## Stage 3.7.6 browser types and suspendable events

A handler can now wait for the next engine update and keep its Go stack,
local variables and deferred calls. Register the same guest API on the
build and replay contexts. The release still uses `RunIR(ir)`.

### Connecting a frame source

Use [`interp.Async` and `interp.Await`](../../interp/async.go) in
`HostPackage.Funcs` or `HostObject.Methods`. The embedding program supplies
the event source. In this example, `onKey` subscribes to key presses and
`next` registers a one-shot listener that receives the next frame's delta
in seconds. Both registrations return promptly with a cleanup function.

```go
type keyCode int64

func controls(onKey func(func(keyCode)) func(), next func(func(float64)) func()) interp.HostPackage {
    return interp.HostPackage{
        Path: "example.org/controls", Name: "controls",
        Types: map[string]reflect.Type{"Key": reflect.TypeFor[keyCode]()},
        Funcs: map[string]any{
            "OnKey":         interp.Async(onKey),
            "WaitNextFrame": interp.Await(next),
        },
    }
}
```

The guest sees ordinary Go calls. This script prints the key and the sum
of two frame intervals for the first press. It leaves the browser free to
deliver each new frame.

```go
package main

import "example.org/controls"

func main() {
    done := make(chan struct{})
    started := false
    off := controls.OnKey(func(k controls.Key) {
        if started {
            return
        }
        started = true
        dt := controls.WaitNextFrame()
        dt += controls.WaitNextFrame()
        println(int64(k), dt)
        close(done)
    })
    <-done
    off()
}
```

- `Async` starts a guest goroutine per delivery of a void callback.
  Predicates and callbacks with results remain synchronous. An ordinary
  3.7.5 subscription retains its original behavior. Handlers can overlap.
  Unsubscribing stops new deliveries. An already started handler can
  finish its own work while the guest is still alive.
- `Await` consumes the last parameter of a host registration, a single
  completion callback with no results. Its parameters become the return
  values seen by the guest. Other arguments and the method receiver stay
  in place. The first completion wins, including inline completion. Each
  invocation owns a separate subscription and releases it on return.
- Call an awaitable function from guest main, an `Async` handler or another
  guest goroutine. Waiting inside a synchronous JS callback fails with a
  diagnostic because that callback owns the browser stack. Host bindings
  should register continuations with their scheduler and return promptly.
  A CPU-bound loop can still block the browser.
- Keep main alive while processing events. Cancellation, guest exit or an
  unhandled async panic ends the run and revokes pending completions.
  An unhandled panic is reported to the caller of `RunIR`.

### Values across the two Wasm heaps

- Register named scalar types and non-empty named interfaces in
  `HostPackage.Types`. A public name such as `Key` can refer to different
  implementation types with the same underlying kind. Interface methods
  must be exported and use supported signatures. A concrete host object
  and its guest proxy must both implement the interface. Expose the
  required methods through `HostObject.Methods`.
- Host functions and methods may be variadic. Callback signatures remain
  fixed. One-dimensional slices are copied, preserving nil and empty
  slices. Object elements retain their per-run handle identity.
- `any` carries nil, supported scalar values, registered object pointers
  and slices of supported elements, including `[]any`. The bridge checks
  dynamic type tags and bounds message size, element count and nesting.
  Arbitrary structs, maps, functions and unregistered pointers cannot
  travel as dynamic values.
- Adding unrelated types leaves a saved binding valid. Changing a named
  scalar's width, a referenced interface method or a binding's callback
  mode requires recompiling the script. These features target js/wasm.

[The integration test](../../interp/frames_test.go) and its
[Wasm host](../../interp/testdata/frames/main.go) exercise named keys,
interface methods, variadic messages, overlapping waits, cancellation,
panic and replay. Run `go test -count=1 ./interp -run '^TestBrowserFrames$'`
with the browser toolchain. The host uses `requestAnimationFrame` in a
browser and `setTimeout` in Node.

## Execution model

Keep the existing frontend, Go SSA, LLVM lowering and default AOT commands.
For standalone programs, use LLVM ORC LLJIT in a separate native runner.
The runner can exit with the program, including on `os.Exit` or an unrecovered
panic. It runs trusted code with the caller's permissions.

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
   - **Stage 3.5** adds the embedding API and reusable IR images. Verify
     replay after moving the image and removing the source.
   - **Stage 3.7.1** lets a native host load a library image. Verify runtime
     and package initialization, entry validation and the single-load limit.
   - **Stage 3.7.2** exposes the single-file script lifecycle. Verify
     argument passing, rebuilds, clean shutdown, panic and exit reporting.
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
