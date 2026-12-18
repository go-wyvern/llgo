#!/usr/bin/env bash
# Optional libLLVM reactor. Use a private build directory and never install
# compilers, SDKs or sysroots outside it.
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p build
cd build

fetch() {
    if [[ ! -f "$2" ]]; then
        curl -fL --retry 3 -o "$2.tmp" "$1"
        mv "$2.tmp" "$2"
    fi
    echo "$3  $2" | shasum -a 256 -c -
    tar -xzf "$2"
}
base=https://github.com/WebAssembly/wasi-sdk/releases/download/wasi-sdk-33
fetch "$base/wasi-sysroot-33.0%2Bm.tar.gz" wasi-sysroot-33.0+m.tar.gz \
    063bc1b56582b9923e08ac9b89e58789618d851763f01530b3ff20b9e5df0ca3
fetch "$base/libclang_rt-33.0%2Bm.tar.gz" libclang_rt-33.0+m.tar.gz \
    d3302760b78c8c50f2875650833b3584479131eab9ec2e6c72f7dfec26288be3
fetch https://registry.npmjs.org/@live-codes/llvm-wasm/-/llvm-wasm-0.1.0.tgz llvm-wasm.tgz \
    e75ec5b39a1750faa2792a6671dc917b5ea321a857d822daa39e1436e0551d75

lib=wasi-sysroot-33.0+m/lib/wasm32-wasip1
cc=(clang --target=wasm32-wasip1 --sysroot=wasi-sysroot-33.0+m -Oz)
archives=()
for archive in package/out/lib/libLLVM*.a.gz; do
    gzip -dc "$archive" > "${archive%.gz}"
    archives+=("${archive%.gz}")
done
"${cc[@]}" -D_WASI_EMULATED_SIGNAL -D_WASI_EMULATED_MMAN -D_WASI_EMULATED_GETPID \
    -D_WASI_EMULATED_PROCESS_CLOCKS -Ipackage/wasi-compat/include -include wasi-compat.h \
    -c package/wasi-compat/compat.c -o compat.o
"${cc[@]}" -Ipackage/out/include -c ../testdata/reactor.c -o reactor.o
wasm-ld -o compiler.wasm --no-entry --export=_initialize --export-memory \
    --export=malloc --export=free --export=compile --export=last_error --export=output_size \
    --stack-first -z stack-size=2097152 -O3 --strip-all --compress-relocations \
    "$lib"/crt1-reactor.o reactor.o compat.o "${archives[@]}" \
    -L"$lib/noeh" -L"$lib" -lc++ -lc++abi -lc \
    -lwasi-emulated-signal -lwasi-emulated-mman -lwasi-emulated-getpid -lwasi-emulated-process-clocks \
    libclang_rt-33.0+m/wasm32-unknown-wasip1/libclang_rt.builtins.a
