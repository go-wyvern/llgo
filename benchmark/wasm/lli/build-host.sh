#!/usr/bin/env bash
set -euo pipefail
sdk=${LLVM_WASI_DIR:-../browser-llvm/build}
out=build
mkdir -p "$out"
em++ -Oz -DNDEBUG -fno-exceptions -fno-rtti -std=c++17 -I"$sdk/package/out/include" -c testdata/bridge.cpp -o "$out/bridge.o"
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
llvm-ar d "$out/liblli.a" compat.c.obj
