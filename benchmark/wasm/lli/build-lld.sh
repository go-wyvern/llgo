#!/usr/bin/env bash
# Invoked by build-host.sh --with-compiler from this directory.
set -euo pipefail
sdk=$1
out=$2
version=20.1.8
tarball="$out/lld-$version.src.tar.xz"
if [[ ! -f "$tarball" ]]; then
    curl -fL --retry 3 -o "$tarball.tmp" \
        "https://github.com/llvm/llvm-project/releases/download/llvmorg-$version/lld-$version.src.tar.xz"
    mv "$tarball.tmp" "$tarball"
fi
echo "8281462d62cae67dfe5fdbb4da0d82bc62e0a86d4d4f758b0b601d44f09fd987  $tarball" | shasum -a 256 -c -
src="$out/lld-$version.src"
obj="$out/compiler"
mkdir -p "$obj/lld/Common"
tar -xf "$tarball" -C "$out"
patch -s -d "$src" -p1 <testdata/lld.patch
: >"$obj/VCSVersion.inc"
sed "s/@LLD_VERSION@/$version/g" "$src/include/lld/Common/Version.inc.in" >"$obj/lld/Common/Version.inc"

# Use the native tool's own OptParser.td. LLVM 22 and 23 append an unused
# subcommand index to each option. The LLVM 20 driver expects no such field.
llvm-tblgen -I "$(llvm-config --includedir)" -gen-opt-parser-defs "$src/wasm/Options.td" |
    sed 's/, nullptr, 0)$/, nullptr)/' >"$obj/Options.inc"

# Compile only the Wasm driver and its support code. The generic dispatcher
# requires process crash recovery, which is unavailable in the WASI archives.
export sdk src obj
for file in "$src"/{Common,wasm}/*.cpp testdata/compiler.cpp; do
    [[ "$file" == */DriverDispatcher.cpp ]] || printf '%s\0' "$file"
done | xargs -0 -P "${JOBS:-4}" -n 1 bash -c '
    clang++ --target=wasm32-wasip1 --sysroot="$sdk/wasi-sysroot-33.0+m" \
        -Oz -DNDEBUG -std=c++17 -fno-exceptions -fno-rtti \
        -D_WASI_EMULATED_SIGNAL -D_WASI_EMULATED_MMAN -D_WASI_EMULATED_GETPID \
        -D_WASI_EMULATED_PROCESS_CLOCKS -I"$sdk/package/wasi-compat/include" -include wasi-compat.h \
        -I"$sdk/package/out/include" -I"$src/include" -I"$obj" -c "$1" -o "$obj/${1##*/}.o"
' compile

# Reuse the PIC backend from the standalone measurement without exporting
# its reactor API. Keep both LLVM and LLD on the same C++ ABI.
clang --target=wasm32-wasip1 --sysroot="$sdk/wasi-sysroot-33.0+m" -Oz -I"$sdk/package/out/include" \
    -Dcompile=llgo_codegen -Dlast_error=llgo_codegen_error -Doutput_size=llgo_codegen_size \
    -c ../browser-llvm/testdata/reactor.c -o "$obj/codegen.o"
# LLVM Support uses this WASI dirent conversion. Do not pull in a second libc.
llvm-ar p "$sdk/wasi-sysroot-33.0+m/lib/wasm32-wasip1/libc.a" __wasilibc_dt.c.obj >"$obj/dirent.o"
emcc -Oz -c testdata/compiler-compat.c -o "$obj/random.o"
