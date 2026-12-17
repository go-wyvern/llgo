#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
    echo "usage: sh build.sh <output>" >&2
    exit 2
fi

config=${LLVM_CONFIG:-llvm-config}
version=$("$config" --version)
if [ "${version%%.*}" != 23 ]; then
    echo "llgo-jit requires LLVM 23, found $version" >&2
    exit 1
fi

# Use the same LLVM installation for the compiler, headers and shared library.
bindir=$("$config" --bindir)
libdir=$("$config" --libdir)
library=$("$config" --link-shared --libfiles orcjit native irreader)
output=$1
set --
if [ "$(uname -s)" = Darwin ]; then
    orc_rt=$("$bindir/clang" --print-file-name=liborc_rt_osx.a)
    if [ ! -f "$orc_rt" ]; then
        echo "llgo-jit requires the Darwin ORC runtime, missing $orc_rt" >&2
        exit 1
    fi
    set -- "-DLLGO_ORC_RUNTIME=\"$orc_rt\""
fi
exec "$bindir/clang++" "$@" -std=c++17 -fno-exceptions -O2 \
    -I"$("$config" --includedir)" "$(dirname "$0")/main.cpp" \
    "$library" "-Wl,-rpath,$libdir" -o "$output"
