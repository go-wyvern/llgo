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
exec "$bindir/clang++" -std=c++17 -fno-exceptions -O2 \
    -I"$("$config" --includedir)" "$(dirname "$0")/main.cpp" \
    "$library" "-Wl,-rpath,$libdir" -o "$1"
