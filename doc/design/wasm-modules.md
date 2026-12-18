# Linked Go packages in the browser

An experimental alternative to a standalone js/wasm executable is a position
independent main package. Build a GoJS host with LLGo, `-tags=llgo.dylink`,
`-O1 -pclntab=none`, and use its matching generated `wasm_exec.js`. The
standard Go loader has a different runtime and ABI.

On the development machine select `interp.TargetJSModule` on an
`interp.Context`, set Dir to the module root and call
`Compile("main.go", source)`. Save the returned bytes unchanged. On the
LLGo host, `Run(code)` recognizes this Wasm dynamic library by its binary
header. The loader checks the `dylink.0` section before allocation.
Build both parts with the same LLGo revision, dependencies and toolchain.
The build uses Clang, wasm-ld and Binaryen with support for shared Asyncify
globals.

Only load trusted code. Each invocation gets fresh script globals, but
imported package state is shared. The two instances have one linear memory,
function table, stack pointer, shadow root chain and scheduler. The loader
allocates static data in scanned host storage, applies data relocations, and
calls init and main via the table. JavaScript is involved at load time.
The Go collector can see script globals and suspended Go frames. Keep one
dynamic host per JS realm and finish all calls before the script returns.

## Compile once and replay

`ctx.Mode` selects the compilation strategy. On a development machine set
`ctx.Target = interp.TargetJSModule` to target a browser. With this target,
switching only `Mode` lets the same caller produce either kind of program.

| Mode | Compile output for a browser | Host build tag for Run |
| --- | --- | --- |
| `interp.Interpreter` | LLVM text for the wasm32 interpreter ABI | `llgo.lli` |
| `interp.JIT` | A dynamic Wasm module | `llgo.dylink` plus `llgo.lli` for the script ABI |
| `interp.Auto` (zero) | Format selected by Target, defaulting to LLVM text inside js/wasm | Depends on the image |

With an empty target on the desktop, Auto and JIT build a native LLGo
JIT image. Auto with `TargetJSWasm` preserves the standalone browser
image. A browser host built with `llgo.lli,llgo.dylink,llgo.wasmcompiler` and the
[static compiler archive](../../benchmark/wasm/lli/README.md#52--static-webassembly-backend-and-lld)
can also select `interp.JIT`. The interpreter and browser compiler use
`Context.Imports` for type checking. Browser JIT uses LLGo's Go SSA and
LLVM lowering to build a native dynamic package, with the same Go calling
convention as `TargetJSModule` on the desktop. The Wasm backend and LLD
run in memory. Without the static compiler, browser JIT requests return
`interp.ErrUnsupported`.

`Run` uses only the bytes to choose a backend. It accepts trusted
interpreter text and bitcode, dynamic Wasm, standalone browser images
and native LLGo images. It does not compile source or try another
backend on failure. A host built with both browser tags can run both
IR and dynamic Wasm in the same session. Each format still needs its
own compatible host symbols. See the [mixed replay test](../../benchmark/wasm/lli/README.md#51--mixed-replay).
The older `CompileIR` and `RunIR` methods retain explicit Target selection.

## 3.8.1

The initial experiment supports a small runtime export set. It does not
change the existing native JIT or standalone browser image format. Run
`go test ./interp -run '^TestDynamicModule$' -v` with emcc, LLVM, wasm-opt
and Node available. The test compiles the script separately, runs it twice,
checks fresh globals and shared allocation/collection counters, and checks
object retention and reclamation under repeated GC.

## 3.8.2

Import a package in the Go host's main package to expose it. An ordinary
blank import works too. The linker scans the actual archives with llvm-nm
and keeps the selected package symbols, methods, variables and the runtime.
Scripts import by the usual Go path. The loader resolves function imports
and the data and function address tables without proxy code. A missing
package or symbol fails before main. This is a linkage convention for
trusted applications, not an access control boundary.

The shared fixture proves pointer identity, mutation of a host variable
via a pointer method and package initialization exactly once across two
independent script starts.

## 3.8.3

The side module uses wasm-ld's global offset tables. For a weak type
descriptor present in both modules, the host address takes precedence.
Script-local functions and data get their own slots and relocated addresses
before applying the data relocations. This preserves named types and the
method-signature identities used for Go interface matching. The test passes
an embedded Go type to the host, uses reflection to clone it, calls a
promoted method through a host interface and checks the result in the script.

## 3.8.4

Use `ctx.StartModule(ir)` on a dynamic LLGo host if a script registers
callbacks that outlive its main function. The returned module retains the
data and table slots. After the host has unsubscribed callbacks and stopped
the script's goroutines, call `module.Close()`. Close is idempotent and does
not cancel running Go code. `Run` is for the synchronous lifetime, including
a main that owns an event loop. It releases the module on return.

The host fixture runs GC after main returns and invokes the same captured
closure twice. A channel, goroutine and timer force the shared scheduler to
suspend and resume the callback. The test then unsubscribes and closes
before repeating with fresh globals.

## 3.8.5

For release builds supply the matching main Wasm file in `ctx.ModuleHost`
on the build machine. This is optional for simple scripts. The compiler
reads the host's global exports, replaces duplicate weak type descriptors
with imports and eliminates unused transitive metadata before codegen.
This prevents reflect metadata for an embedded type from pulling every
private implementation dependency into the script. Include packages that
define public type aliases in the host's direct imports. The resulting
module can be run with the usual `Run` API without source or a compiler.

```go
ctx := interp.NewContext(interp.JIT)
ctx.Target = interp.TargetJSModule
ctx.ModuleHost, err = os.ReadFile("host.wasm")
if err != nil {
    return nil, err
}
return ctx.Compile("main.go", src)
```

The optional single-worker fiber cache now also supports matching custom
stack sizes up to 512 KiB. Select the stack budget at host build time.
The default stack size is unchanged.

## 3.8.6

Host and script now use WebAssembly SjLj with a shared exception tag. This
lets a deferred script function recover a panic raised by the host. Rebuild
both with matching tools. Do not override SUPPORT_LONGJMP in EMCC_CFLAGS.
The end-to-end test also passes a []byte through an interface and checks
that the host recognizes its composite descriptor.

A dynamic host runs Binaryen optimizations after Asyncify. The single-worker
linear collector skips the payload of large allocations that are explicitly
known to contain no pointers. The optional fiber cache matches stacks by
size to avoid allocating half-megabyte stacks at each scheduling burst.

Close releases table entries and drops the explicit module root. A retained
object, an interface type cache or reflect metadata can still keep the
module's data allocation alive. Do not depend on unloading reclaiming all
bytes. The compiler still runs on the development machine. No LLVM tools
or source files are required for browser playback.

For a release host where diagnostics can be traded for throughput, add
`llgo.wasm.nocallers` to the build tags with `-pclntab=none`. LLGo skips
logical caller-frame instrumentation in this build. Host calls to
`runtime.Caller`, `runtime.Callers` and stack traces may be incomplete.
GC roots, cooperative scheduling and panic recovery remain enabled.
Debugger builds keep logical frames. Omit this tag when diagnosing an error.

## 3.8.7

A release host exports `__llgo_module_nocallers`. When given that host,
`Compile` uses the same caller policy and the dynamic runtime for the
script. Without the marker, including when no host is supplied, the script
keeps its previous instrumentation. Rebuild the host and the saved script
together to use the new optimizations. For example, from a host package
with an LLGo runtime matching the compiler, run

```sh
GOOS=js GOARCH=wasm llgo build -tags=llgo.dylink,llgo.wasm.nocallers -pclntab=none -O2 -o host.wasm .
```

- For dynamic hosts built at `-O3`, `-Os` or `-Oz`, keep the requested
  LLVM and final Binaryen optimization levels and run the Emscripten
  link driver at `-O2`. Its combined JS and Wasm dead code elimination
  would otherwise discard the Asyncify globals used by saved modules.
- The single-worker JS runtime reuses immutable heap boxes for a struct
  whose sole field is `any`. It compares the two inner interface words and
  preserves the outer type. The collector drops every cache entry before
  marking. A larger mark work list reduces rescans of wide object graphs.
- The JS compiler can omit the entry poll on small, bounded call paths.
  Recursive calls, indirect calls and loop backedges retain polls. Concrete
  comma-ok assertions on small values can avoid unnecessary root stores.
  Speed-optimized builds can inline small scalar conversions in the package
  defining them.
- The linear collector keeps the first active panic in the goroutine's
  scanned storage. Additional simultaneous panics have independent roots.
  A registered defer surrounding a call to a `func()` parameter can accept a
  panic through normal returns when all intermediate calls are direct,
  immediately return without results and have no deferred work. The
  runtime checks the callee and defer frame at each handoff. The guard
  branches into its existing defer dispatcher before any subsequent user
  code. Other panics, including nested unwinds, still use Wasm SjLj.

Run `go test -count=1 -run '^TestDynamicModule$' ./interp` with the LLGo
WebAssembly toolchain and Node available. Both host profiles exercise a
saved script compiled with and without host metadata, repeated loading,
cross-module recovery, GC and suspended callbacks.

## 3.8.8

The single-worker JS host can retain up to 32 pairs of cleared Fiber and
Asyncify stacks with `llgo.wasm.fibercache`. The cache grows on demand and
uses up to 8 MiB for 128 KiB stacks or 32 MiB for 512 KiB stacks. The
previous limit was 16 pairs. Each pair is reused only at its own size.
The dynamic collector still traces the root list links of an idle stack.
It scans the entire payload again as soon as the pair leaves the cache.

On the single-worker dynamic JS target, marking filters non-heap words
against the usable segment before looking up block metadata. When sweeping
an aligned group of 16 blocks, the collector can release unmarked objects
together if no tail belongs to a live object. The allocator clears the
entire block range, including padding, before reuse. Bytes in free blocks
can remain in linear memory until then. Explicit root release continues
to clear storage immediately.

The JS loader waits for Asyncify completion or program exit. It keeps the
polling fallback for older factories and those with an existing waiter.
The loader leaves browser animation timing and vertical sync alone. To
measure a frame-driven host, compare foreground animation callbacks with
actual script updates. Record collection counts and callback durations
separately. A callback that coincides with GC also includes user work.

Run the following checks with the matching LLGo WebAssembly tools and Node:

```sh
(cd runtime && go test ./internal/runtime/tinygogc ./internal/wasmcontext)
go test ./internal/build -run 'TestWasmGCSegmentBoundariesAndSweep|TestGoJSLoaderJavaScript'
go test -count=1 ./interp -run '^TestDynamicModule$'
```

## 3.8.9

The [browser LLVM benchmark](../../benchmark/wasm/browser-llvm/README.md)
compiles LLGo-generated LLVM IR and links a dynamic Wasm module inside a
worker. Its optional LLGo host verifies the resulting bytes with `RunIR`.
The benchmark compares Clang and a reusable libLLVM reactor, including cold
and warm timings, transfer size and memory. It covers a non-suspending
fixture. For browser compilation from Go source, see below.

## Browser script modules

A host built with `llgo.lli,llgo.dylink,llgo.wasmcompiler` embeds the LLVM
WebAssembly backend, the Wasm port of LLD and the Asyncify pass. See the
[build and replay tests](../../benchmark/wasm/lli/README.md). The host can
compile a single Go source file using the exported host package types.
For trusted scripts, the public calls are

```go
ctx := interp.NewContext(interp.JIT)
ctx.Imports = imports
code, err := ctx.Compile("main.go", src)
if err != nil {
    return err
}
_, err = ctx.Run(code)
return err
```

`Compile` returns owned bytes. `Run` detects the format from these bytes.
A script compiled with `interp.Interpreter` uses the LLVM interpreter in
the host. A script compiled with `interp.JIT` is loaded as a dynamic Wasm
module. It shares the host's memory, table, runtime, handles and Asyncify
state. The browser's Wasm engine compiles the loaded module. There is no
separate compiler instance. Store artifacts with the corresponding host
and rebuild them when the host's ABI or registrations change.

### Native browser compilation (5.8)

Use `chore/wasmimports -native` on the build machine to generate matching
type metadata. Load the archive with `interp.ReadImports`. Keep each host
package reachable in the main Wasm link, for example via blank imports.
A compiler host uses the `llvm-wasm` Go bindings beside its archive. The
build selects them using a private Go workspace. The binding generator
uses headers from the matching LLVM WASI SDK.

Both compilers use `cl`, `ssa`, large aggregate and C ABI lowering, and
`internal/jsmodule.Prepare`. The browser passes the module directly to
LLVM. The desktop uses an intermediate IR file and driver tools. The
generated modules share the native package ABI but optimizer versions
and options can differ. Each exports `main.init` and `main.main`, imports
the host's GC root chain and calls host symbols directly. A language
frontend that extends Go types through `Context.Import` gets a separate
type graph so its synthetic methods cannot affect the native ABI.

Older modules with a `__llgo_script_v1` export still use the interpreter's
word dispatcher and callback table. New JIT output does not require that
dispatcher. Native closures retain ordinary Go references. Unsubscribe
them from the host before releasing a module's function table slots.

`Run` closes the script when main returns. If a script installs callbacks
that must outlive main, keep the handle from `StartModule` (Wasm) or
`StartLLI` (IR), check `Err` after dispatch, unsubscribe and call `Close`.
A suspended callback retains its table slots until it returns.

### Compiler and game memory (5.9)

Rebuild the compiler archive, the LLGo driver and the host together.
For the single-worker browser JIT, the stages of `Compile` use the
following lifetimes.

* Dispose of the LLVM program once the linker has produced independent
  bytes. Binaryen copies those bytes into its own input and returns the
  linker's buffer to the allocator.
* Optimize the instructions and branches introduced by Asyncify before
  the final local cleanup. Copy the resulting module into Go memory and
  release the output vector while the compiler lock is still held.
* Run a collection after leaving the lowering frame. This makes dead
  frontend storage available for reuse. The high-water mark of the
  WebAssembly memory remains visible to the host. Loading an existing
  image bypasses all of these steps.

A compiler host supplies its loader with the exported symbols of known
concrete methods that do not need a recover scope. This allows promoted
method wrappers to use the same decision as a build with dependency
bodies. Missing information keeps the original conservative behavior.
Keep the loader, host and saved modules together. Regenerate modules
when changing the host, including changes to its handling of `recover`.

With `llgo.wasm.fibercache`, the aligned Fiber size determines the
Asyncify buffer size. The latter must cover at least the profile default.
For example, a 512 KiB Fiber in a compiler host uses a 1 MiB Asyncify
buffer. Reuse restores both capacities. The 32-entry cache can retain
48 MiB with that configuration or 64 MiB with the 1 MiB default.

### One-shot browser compiler (5.10)

A browser editor can use the static LLVM toolchain without keeping the
compiler heap in the running program. Build the same host package twice
with the same LLGo revision and direct imports. Both builds need
`llgo.dylink`. Only the compiler needs `llgo.lli,llgo.wasmcompiler`,
the compiler archive and the import metadata. Keep each Wasm file with
its matching `wasm_exec.js`. Serve Wasm as `application/wasm`.

Start the runtime with `new Go()` and `go.run(instance)` as usual. Once
the host has registered its callbacks, an editor can compile a new image
asynchronously. For example, suppose the compiler main registers a JS
function called `build` that accepts a file map and calls
`ctx.Compile` in JIT mode.

```js
async function compile(files, signal) {
    const {image} = await Go.compileInWorker({
        loader: "/compiler/wasm_exec.js",
        wasm: "/compiler/host.wasm",
        entry: "build",
        args: [files],
        signal,
        onProgress(stage, at) {
            console.log(stage, at - performance.timeOrigin);
        },
        timeoutMs: 120000
    });
    return image;
}
```

* The compiler loader doubles as the worker script. It starts its own
  main, waits for the named callback, and invokes it with the supplied
  arguments. Use a worker-compatible main that stays alive to serve
  callbacks. Keep the URLs and callback name under application control.
  Use ordinary cloneable inputs such as strings and `Uint8Array` values.
* Optional `onProgress(stage, at)` receives worker milestones in order.
  `ready` is immediately before the worker invokes the entry, `go` follows
  Go source validation, `ssa` follows type checking and Go SSA construction,
  and `ir` follows lowering to LLVM IR. `at` is the worker's
  `performance.timeOrigin + performance.now()` in milliseconds. Subtract
  the window's time origin to compare it with local `performance.now()`.
  Use promise fulfillment for the final handoff, including code generation,
  linking and worker teardown. Earlier loaders may omit progress entirely.
  A synchronous exception from the observer rejects the build.
* Pass `profile: true` to get an additional `stats` object on a successful
  build. `goMs`, `ssaMs` and `irMs` are successive frontend intervals from
  `ready`. The native backend reports `verifyMs` (including target setup),
  `optimizeMs`, `codegenMs`, `linkMs`, `disposeMs` and `asyncifyMs` (including
  Binaryen cleanup). `functions` and `optimizedFunctions` count IR definitions
  before and after LLVM passes. `objectBytes` and `linkedBytes` are the
  relocatable object and linked module sizes before Asyncify. Use
  `image.byteLength` for the final size. Worker setup, counts, byte copies
  and message delivery can add wall time. Rebuild the compiler archive,
  compiler host and both loaders together when upgrading.
* `optLevel` selects LLVM optimization and Wasm code generation for the
  side module only. The default is `2`. Specify `0`, `1` or `2` as a number.
  All levels run global dead-code elimination before the requested LLVM
  pipeline so that unused host methods do not become unresolved imports.
  They keep the same dynamic ABI and Asyncify handling. Profile a real
  application before choosing a lower level. A faster optimizer can leave
  more work for code generation, Asyncify and the running program.
* A newly built host loader also carries a list of non-suspending leaf
  exports derived from its linked Wasm. Distribute the loader with that
  exact host. The worker skips Asyncify handling for these direct imports
  only. Unknown instructions, missing facts, imports from other modules
  and indirect calls remain conservative. `stats.leafImports` counts
  matched function imports, not the number of removed instructions.
* The runtime loader supplies the target's global symbols and method
  facts. The compiler and runtime must agree on the package ABI. The
  worker does not receive the runtime memory, table or Go objects.
* The callback must complete one successful native module compilation.
  It may return a promise. Throwing, rejecting or returning an `Error`
  fails the build, including after a module was emitted. The result
  contains the independent `image` bytes and `memoryBytes`, the capacity
  of the compiler's linear memory at handoff. The latter does not
  measure live data or process memory.
* The caller terminates the worker before the promise settles, including
  on cancellation, timeout or failure. Use an `AbortController` to cancel
  superseded edits. Each outstanding build has its own compiler heap.
  Cold startup and peak memory during compilation remain costs.
* Pass the bytes to the runtime's existing saved-image path and then
  `Context.Run`. For an existing image, skip the worker entirely.
  The resulting side module shares the **runtime** memory and table.
  Compiling directly in the running host still uses its original heap
  and synchronous API. Existing applications must opt into the asynchronous
  editor step.

### Reuse generated code for numeric edits

Set `incremental: true` on every `Go.compileInWorker` call in an editing
session. The compiler needs unmodified host metadata from `ReadImports`.
It retains one private copy of a successful side module per live host.
The compiler Worker still terminates after each build.

For repeated edits, pass the same `WebAssembly.Module` as `wasm` on each
call. Compute it once with `await WebAssembly.compileStreaming(fetch(url))`.
Each worker instantiates it in its own heap. A new compiler object starts
a new session. A URL also works, but the worker then hashes the compiler
bytes with Web Crypto before reusing any code. A URL without Web Crypto
always compiles normally.

The compiler type-checks the actual Go source on every call. It lifts
eligible `int` and `float64` literals in assignments and ordinary typed
non-variadic calls into private data tables. The cold build compiles that
template and links the tables into the side module. Changing such a literal
can then reuse all generated functions. A fresh Worker checks the compiler
identity, import archive digest, source template, filename, host, link options
and data layout
before writing the new words into an isolated copy of the module. This bypasses
SSA, IR generation, LLVM, LLD and Asyncify. A hit reports `reusedCode: true`
and the `reused` progress event. Edits to control flow, constant expressions,
bounds, callees or other template text require a full build. Any source error
still fails the build. Lifting a literal can add a load and limit constant
folding, so enable this option for editing sessions.

For example, keep the runtime host alive across edits. Pass a new set of
files for each build. Discard the compiled compiler when the editor closes.

```js
const compiler = await WebAssembly.compileStreaming(fetch("compiler/host.wasm"));
async function build(files) {
    const {image, reusedCode, stats} = await Go.compileInWorker({
        loader: "compiler/wasm_exec.js", wasm: compiler, entry: "build",
        args: [files], incremental: true, profile: true
    });
    console.log(reusedCode, stats);
    return image;
}
```

On a hit the progress sequence is `ready`, `go`, `reused`. With profiling
enabled, `reusedMs` covers the interval after `go` through type checking
and updating the copy. Measure the whole promise to include worker startup,
input handling and the transfer back to the caller.

### Recompile changed functions (5.13)

Use `incremental: "function"` for logic edits in the one-shot browser
compiler. Keep the runtime host alive and pass the same compiled compiler
object between calls. The result is a complete, runnable side module.
The host loads it through the usual `interp.Run` path on the next start.
This does not replace code inside an already running game.

```js
const wasm = await WebAssembly.compileStreaming(fetch("compiler/host.wasm"));
async function build(files) {
    const start = performance.now();
    const result = await Go.compileInWorker({
        loader: "compiler/wasm_exec.js", wasm, entry: "build",
        args: [files], incremental: "function", profile: true, optLevel: 2
    });
    console.log(performance.now() - start, result.reusedCode, result.stats);
    return result.image;
}
```

Rebuild the compiler archive with `bash build-host.sh --with-compiler` in
`benchmark/wasm/lli` before rebuilding the compiler Wasm and loaders. The
native compiler and Asyncify entry points have new arguments. Use the
matching dynamic host and compiler with `llgo.wasm.nocallers`, a native
import archive loaded via `ReadImports`, and a single generated Go source
file. Choose the loader URL and exported build entry for your host.
The default settings and `incremental: true` retain their previous behavior.
Switching between numeric and function edits starts a new cache.

1. Every call checks the complete Go source. The compiler fingerprints
   declarations, file identity and the import archive separately from each
   function or method body. XGo line directives may move without changing
   the surrounding code. There is no retained compiler heap.
2. The first build gives each editable function a distinct exported slot.
   Cross-function calls stay opaque during LLVM optimization. Escape
   analysis, recovery, polling and suspension are conservative at these
   boundaries. A body edit cannot invalidate a caller by changing a fact
   that was inlined or inferred from the previous body. This can cost
   runtime performance compared with a normal optimized build.
3. On an edit, only the selected source bodies and their nested closures
   enter function lowering. Unchanged declarations remain visible. LLVM,
   LLD and Asyncify process the update. The merger checks signatures,
   resolves calls and globals by name, then replaces the selected code
   bodies in a copy. Table slots, imports, data and all other function
   indices stay fixed. Identical source can reuse the whole module.
4. Changes to declarations, signatures, initializers or the order in
   which Go initializes package variables rebuild the base.
   New imports, incompatible GC frame maps, a changed closure set, private
   addresses, unsupported instructions or incompatible exports also cause
   a full build. Generic function declarations and compiler pragmas disable
   this optimization. Source errors are reported to the caller.

On a hit `reusedCode` is true. With `profile: true`, `stats.compiledFunctions`
lists the selected top-level Go symbols and `stats.reusedFunctions` counts
the remaining source functions. `stats.functions` counts LLVM definitions,
including generated helpers. `stats.patchBytes` is the intermediate module
size when a patch was attempted. A rejected update can report a
`stats.fallback` reason. A successful edit normally emits `ready`, `go`,
`ssa`, `ir`, `reused`. The last interval includes backend work and merging.
Measure the promise for total elapsed time. It includes Worker creation
and copying the full image back, and excludes initial compiler preparation
and restarting the game.

### Cold compilation of dynamic modules (5.14)

On a browser host, `interp.JIT` selects compilation to a dynamically
linked Wasm module. The compiler Worker uses LLGo to lower Go SSA to LLVM
IR, the LLVM WebAssembly backend to emit an object, LLD to link it and
Binaryen to prepare suspension points. The image returned by `Compile`
can also be saved. `Run` dispatches on the image header. The JS loader
instantiates Wasm with the host's memory and table. The browser engine
compiles Wasm to machine code. LLVM ORC is not involved in this path.
Selecting `interp.Interpreter` at compile time instead produces an LLVM
input for an interpreter-enabled host.

The following optimizations work on the first compilation without a
previous image or a persistent compiler heap.

* **5.14.1.** The frontend reads the matching host's exported globals
  before constructing type descriptors. A known descriptor needs only
  a declaration. This avoids traversing its method signatures and
  generating reflection bridges that would be discarded by global DCE.
  Side modules without a static type registry emit method-expression
  descriptors at explicit uses. Static type registration and builds
  that track method reachability retain the existing metadata edges.
  This does not add dynamic type registration. Reflective calls that
  synthesize a signature at runtime still need a matching call bridge.
* **5.14.2.** With caller tracking disabled, a synthetic wrapper can
  project an embedded pointer directly from a value receiver. The spill
  must be private, and there must be no intervening poll. The forwarded
  pointer remains rooted. Subsequent nil checks still run. When the
  Wasm ABI passes a private copy by address, a local method table can
  use the pointer entry for both slots if the selection passes through
  an embedded pointer. Ordinary calls and explicit Go method expressions
  keep their original value ABI. Direct scalar receivers and declared
  methods keep independent entries.
