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
libs=( Analysis AsmParser BinaryFormat BitReader BitstreamReader CodeGen Core DebugInfoDWARF Demangle ExecutionEngine IRReader Interpreter MC MCParser Object ProfileData Remarks RuntimeDyld Support Target TargetParser TextAPI TransformUtils )
{
 echo "create $out/liblli.a"
 echo "addmod $out/bridge.o"
 echo "addmod $out/compat.o"
 for lib in "${libs[@]}"; do echo "addlib $sdk/package/out/lib/libLLVM$lib.a"; done
 echo save
 echo end
} | llvm-ar -M
llvm-ar d "$out/liblli.a" compat.c.obj Execution.cpp.obj
llvm-ar r "$out/liblli.a" "$out/Suspend.o"
