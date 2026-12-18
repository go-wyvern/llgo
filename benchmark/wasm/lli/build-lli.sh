#!/usr/bin/env bash
# Reuse the pinned, checksum-verified WASI SDK and LLVM archives from 3.8.9.
set -euo pipefail
cd "$(dirname "$0")"
sdk=${LLVM_WASI_DIR:-../browser-llvm/build}
if [[ -z "${LLVM_WASI_DIR:-}" && ! -f "$sdk/compat.o" ]]; then
    bash ../browser-llvm/build-llvm.sh
fi
mkdir -p build
lib="$sdk/wasi-sysroot-33.0+m/lib/wasm32-wasip1"
clang --target=wasm32-wasip1 --sysroot="$sdk/wasi-sysroot-33.0+m" -Oz \
    -I"$sdk/package/out/include" -c testdata/interpreter.c -o build/interpreter.o
wasm-ld -o build/interpreter.wasm --wrap=dlopen --no-entry --export=_initialize --export-memory \
    --export=malloc --export=free --export=load --export=last_error --export=step --export=unload \
    --stack-first -z stack-size=2097152 -O3 --strip-all --compress-relocations \
    "$lib"/crt1-reactor.o build/interpreter.o "$sdk"/compat.o "$sdk"/package/out/lib/libLLVM*.a \
    -L"$lib/noeh" -L"$lib" -lc++ -lc++abi -lc \
    -lwasi-emulated-signal -lwasi-emulated-mman -lwasi-emulated-getpid -lwasi-emulated-process-clocks \
    "$sdk"/libclang_rt-33.0+m/wasm32-unknown-wasip1/libclang_rt.builtins.a
