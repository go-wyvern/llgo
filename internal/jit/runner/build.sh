#!/bin/sh
set -eu

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
    echo "usage: sh build.sh <output> [driver.cpp]" >&2
    exit 2
fi

config=${LLVM_CONFIG:-llvm-config}
version=$("$config" --version)
if [ "${version%%.*}" != 23 ]; then
    echo "llgo-jit requires LLVM 23, found $version" >&2
    exit 1
fi

# Use the same LLVM installation for the compiler, headers and libraries.
bindir=$("$config" --bindir)
libdir=$("$config" --libdir)
output=$1
driver=${2:-"$(dirname "$0")/main.cpp"}
set --
if [ "$(uname -s)" = Darwin ]; then
    orc_rt=$("$bindir/clang" --print-file-name=liborc_rt_osx.a)
    if [ ! -f "$orc_rt" ]; then
        echo "llgo-jit requires the Darwin ORC runtime, missing $orc_rt" >&2
        exit 1
    fi
    set -- "-DLLGO_ORC_RUNTIME=\"$orc_rt\""
fi
library=$("$config" --link-shared --libfiles orcjit native irreader)
set -- "$@" "$library" "-Wl,-rpath,$libdir" "-Wl,-rpath,@loader_path"
if gcdir=$(pkg-config --variable=libdir bdw-gc 2>/dev/null); then
    set -- "$@" "-Wl,-rpath,$gcdir"
fi
root="$(dirname "$0")/../../.."
exec "$bindir/clang++" -std=c++17 -fno-exceptions -O2 \
    -I"$("$config" --includedir)" -I"$root" "$driver" "$root/jit/native/loader.cpp" \
    "$@" -o "$output"
