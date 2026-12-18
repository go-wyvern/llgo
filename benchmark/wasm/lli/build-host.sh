#!/usr/bin/env bash
set -euo pipefail
sdk=${LLVM_WASI_DIR:-../browser-llvm/build}
out=build
mkdir -p "$out"

# Build the only modified LLVM object against the archive's matching WASI
# libc++ layout. Emscripten's C++ layout differs for Interpreter::ExitValue.
src=https://raw.githubusercontent.com/llvm/llvm-project/llvmorg-20.1.8/llvm/lib/ExecutionEngine/Interpreter
fetch() {
    if [[ ! -f "$out/$1" ]]; then
        curl --retry 3 -fL "$src/$1" -o "$out/$1.tmp"
        mv "$out/$1.tmp" "$out/$1"
    fi
    echo "$2  $out/$1" | shasum -a 256 -c -
}
fetch Interpreter.h 72af9411e499f49d4503ac4710e03ffa161bb3180559b6396932a2de5860c61d
fetch Execution.cpp d682c42459ab23694c472837af99481e9ad64d3febed300c06688245f889c029
patch -s -o "$out/Suspend.cpp" "$out/Execution.cpp" <testdata/suspend.patch
flags=(-Oz -DNDEBUG -fno-exceptions -fno-rtti -std=c++17 -I"$sdk/package/out/include")
clang++ --target=wasm32-wasip1 --sysroot="$sdk/wasi-sysroot-33.0+m" \
    "${flags[@]}" -c "$out/Suspend.cpp" -o "$out/Suspend.o"
em++ "${flags[@]}" -c testdata/bridge.cpp -o "$out/bridge.o"
emcc -Oz -c testdata/compat.c -o "$out/compat.o"
archive="$out/liblli.a"
objects=("$out/bridge.o" "$out/compat.o")
case "${1:-}" in
    --with-compiler)
        bash build-bindings.sh "$sdk" "$out"
        bash build-lld.sh "$sdk" "$out"
        bash build-asyncify.sh "$out"
        archive="$out/liblli-compiler.a"
        objects+=("$out"/bindings/*.o "$out"/compiler/*.o "$out"/asyncify/*.o)
        # wasm-ld only pulls reachable members from this single archive.
        archives=("$sdk"/package/out/lib/libLLVM*.a)
        ;;
    "")
        libs=( Analysis AsmParser BinaryFormat BitReader BitstreamReader CodeGen Core DebugInfoDWARF Demangle ExecutionEngine IRReader Interpreter MC MCParser Object ProfileData Remarks RuntimeDyld Support Target TargetParser TextAPI TransformUtils )
        archives=()
        for lib in "${libs[@]}"; do archives+=("$sdk/package/out/lib/libLLVM$lib.a"); done
        ;;
    *) echo "usage: $0 [--with-compiler]" >&2; exit 2 ;;
esac
{
    echo "create $archive"
    for file in "${objects[@]}"; do echo "addmod $file"; done
    for file in "${archives[@]}"; do echo "addlib $file"; done
    echo save
    echo end
} | llvm-ar -M
llvm-ar d "$archive" compat.c.obj Execution.cpp.obj
llvm-ar r "$archive" "$out/Suspend.o"
