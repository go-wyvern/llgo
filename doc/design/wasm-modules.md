# Linked Go packages in the browser

An experimental alternative to a standalone js/wasm executable is a position
independent main package. Build a GoJS host with LLGo, `-tags=llgo.dylink`,
`-O1 -pclntab=none`, and use its matching generated `wasm_exec.js`. The
standard Go loader has a different runtime and ABI.

On the development machine select `interp.TargetJSModule` on an
`interp.Context`, set Dir to the module root and call
`CompileIR("main.go", source)`. Save the returned bytes unchanged. Set the
same target on the LLGo host and call `RunIR(bytes)`. This image is a Wasm
dynamic library with a dylink.0 header, not LLVM bitcode or a JS factory.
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
not cancel running Go code. `RunIR` is for the synchronous lifetime, including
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
module can be run with the usual `RunIR` API without source or a compiler.

```go
ctx := interp.NewContext()
ctx.Target = interp.TargetJSModule
ctx.ModuleHost, err = os.ReadFile("host.wasm")
if err != nil {
    return nil, err
}
return ctx.CompileIR("main.go", src)
```

The optional single-worker fiber cache now also supports matching custom
stack sizes up to 512 KiB. At most sixteen cleared stack pairs are retained (up to 16 MiB). Select
the stack budget at host build time. The default is unchanged.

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
This does not disable GC roots, safepoints, panic/recover or frame tracking
in a separately compiled script. Debugger builds keep logical frames. Omit
this tag when diagnosing an error.
