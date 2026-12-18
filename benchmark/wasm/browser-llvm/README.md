# Browser LLVM feasibility benchmark

A dedicated browser worker compiles post-ABI LLGo IR into a position-independent
Wasm object and runs LLD to produce a `dylink.0` module. The local server only
serves files and prints JSON reports. The worker checks the module's exports,
runs its initializer and entry point, and verifies the output `1564431467`.
An optional second worker passes the **newly linked bytes** to a real LLGo
host running `interp.Context.RunIR`.

This experiment covers the backend for a trusted, non-suspending integer
loop. The fixture comes from LLGo on the desktop. The browser still needs
the Go frontend, package metadata, host-aware IR lowering and the applicable
exception and Asyncify transforms to compile general Go programs.
The experiment leaves the production interpreter and its build tags unchanged.

## Run locally

From this directory with Node 24 and npm, install the pinned tools and run
the tests. No native LLVM installation is needed for the default benchmark.

```sh
npm ci --ignore-scripts
npm test
npm start
```

Open <http://127.0.0.1:8139/>. The default uses the Clang 20.1.2 IR driver
at `-O2` and LLD 20.1.2 from [browsercc 0.1.1](https://github.com/BertalanD/browsercc).
Both tools run as WebAssembly. Only the JS loaders and the two Wasm binaries
are served from the package. A fresh Emscripten instance handles each command.

For the smaller compiler, run `bash build-llvm.sh` before starting the server.
It verifies SHA-256 digests and links a WASI reactor from the
[LLVM 20.1.8 archives](https://github.com/live-codes/llvm-wasm) and
[WASI SDK 33](https://github.com/WebAssembly/wasi-sdk/releases/tag/wasi-sdk-33).
The build uses Bash, curl, tar, gzip, shasum, clang and wasm-ld (tested with
22.1.8). Allow about 1 GiB of disk space. Rerun `npm test` to include the
reactor's error recovery and repeated compilation checks. Select **Use libLLVM
directly** on the page. The reactor reuses its instance and calls the LLVM C API
for parsing, verification and default target code generation. It omits the
Clang IR optimization pipeline. LLD is the same in both configurations.

To test the optional **RunIR** path, build a host with the LLGo WebAssembly
toolchain and the current checkout before starting the server. The `host`
directory must contain both the generated loader and its matching Wasm.

```sh
export LLGO_ROOT="$(cd ../../.. && pwd)"
mkdir -p host
go build -o host/llgo ../../../cmd/llgo
GOOS=js GOARCH=wasm host/llgo build -tags=llgo.dylink,llgo.wasm.nocallers \
  -pclntab=none -O1 -o "$PWD/host/host.wasm" ./testdata/host
```

The committed input can be regenerated with `go run ./generate.go > testdata/mix.ll`
using the native LLGo build environment. The original was generated with LLVM
23.1.3. Only this fixture was checked for compatibility with LLVM 20.

## Measurement

Use a fresh foreground Chrome profile for each cold run. Start the server
once and open `/?auto&runir` for Clang or `/?auto&runir&lean` for the reactor.
Append `&once=1000` to measure one large input from a cold start. The report
is displayed under **Raw measurements** and printed as a JSON line by the
loopback server. Set `PORT` to change the listening port.

- Each click creates a compiler worker. The default suite compiles 1, 100
  and 1,000 kernels in that order, six times each. Only the first invocation
  starts with cold tools. The last five per size are warm runs. The two
  larger inputs are synthetic copies of the loop with varied constants.
  The benchmark checks that LLD retained every kernel.
- The worker downloads gzip-compressed binaries and imports the JS loaders,
  then calls `WebAssembly.compile` on both binaries in parallel. Resource
  Timing records encoded and decoded body sizes. Cold time runs from the
  start of tool loading to the first successful output check. It excludes
  worker startup, preparing the IR and the separate optional RunIR host.
- Per-build wall time includes tool instantiation as needed, writing inputs,
  code generation, linking and reading back the module. Validation time
  is separate. The worker caches compiled tool modules and recompiles the
  input on every iteration.
- Linear memory is the capacity of each Wasm instance's memory buffer.
  To estimate resident cost, sample renderer RSS externally during the
  interval from `start` to `compiled` (epoch milliseconds). Use a dedicated
  browser profile with a single tab. Compare the same renderer's peak with
  the last sample before starting. Browser GC and code caches affect RSS.
  Short spikes can escape sampling.

## Reference run for 3.8.9

A Mac with Apple M5 and 24 GiB RAM ran foreground arm64 Chrome 159 on
macOS 26.4.1. Each configuration used three fresh profiles for the suite
and three more for the single large input. Every compile passed verification.
All twelve profiles also ran the first module through the LLGo host.
Cold figures are medians of three trials. Warm figures pool 15 samples
per size. Times include a local HTTP transfer where indicated.

| Toolchain or memory metric | Clang + LLD | libLLVM + LLD |
|---|---:|---:|
| Wasm and JS, uncompressed | 62.85 MiB | 39.23 MiB |
| Wasm and JS, gzip | 22.71 MiB | 13.90 MiB |
| Local fetch and JS import | 138.16 ms | 83.49 ms |
| Compile tool Wasm modules | 34.05 ms | 23.44 ms |
| Compiler linear memory, small to large | 138.31 MiB | 4.75–26.19 MiB |
| Linker linear memory | 134.25 MiB | 134.25 MiB |
| Renderer peak RSS increase, single large input | 454.88 MiB | 252.69 MiB |
| Renderer peak RSS increase, 18 builds | 768.00 MiB | 293.47 MiB |

| Kernels | IR bytes | Clang cold incl. load | libLLVM cold incl. load | Clang warm | libLLVM warm |
|---:|---:|---:|---:|---:|---:|
| 1 | 2,263 | 344.26 ms | 186.28 ms | 17.82 ms | 4.53 ms |
| 100 | 81,346 | — | — | 99.75 ms | 25.76 ms |
| 1,000 | 802,246 | 1,310.38 ms | 443.78 ms | 653.97 ms | 169.01 ms |

The host machine sampled `ps` RSS roughly every 83–93 ms. The busiest
renderer began near 100 MiB and peaked at a median 867.58 MiB for Clang
and 392.97 MiB for the reactor across the repeated suites. The worker holds
more than its linear memory, including tool code and transient instances.

For interactive builds, evaluate the reactor first and load the compiler
only on demand. These timings compare complete configurations with different
optimization and instance reuse policies. The large reactor output was
93,288 bytes versus 85,309 bytes for Clang. Measure generated code speed
separately before choosing release settings. A precompiled module can skip
both compiler downloads.
