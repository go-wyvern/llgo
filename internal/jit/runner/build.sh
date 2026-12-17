#!/bin/sh
set -eu

spx=false
if [ "${1:-}" = --spx ]; then
    spx=true
    shift
fi
if [ "$#" -ne 1 ]; then
    echo "usage: sh build.sh [--spx] <output>" >&2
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
set --
if [ "$(uname -s)" = Darwin ]; then
    orc_rt=$("$bindir/clang" --print-file-name=liborc_rt_osx.a)
    if [ ! -f "$orc_rt" ]; then
        echo "llgo-jit requires the Darwin ORC runtime, missing $orc_rt" >&2
        exit 1
    fi
    set -- "-DLLGO_ORC_RUNTIME=\"$orc_rt\""
fi
if "$spx"; then
    # Only the Godot entry point is public. Dead-strip unused LLVM components
    # and keep all non-system runtime dependencies in the release directory.
    zstd=$(pkg-config --variable=libdir libzstd)/libzstd.a
    gc=$(pkg-config --variable=libdir bdw-gc)/libgc.dylib
    dest=$(dirname "$output")
    cp -f "$orc_rt" "$gc" "$dest/"
    set -- "$@" -DLLGO_SPX -dynamiclib -fvisibility=hidden \
        -Wl,-exported_symbol,_gdspx_init -Wl,-dead_strip \
        "-Wl,-install_name,@rpath/$(basename "$output")" \
        "-L$libdir" $("$config" --link-static --libs orcjit native irreader) \
        -lm -lz "$zstd" -lxml2
else
    library=$("$config" --link-shared --libfiles orcjit native irreader)
    set -- "$@" "$library" "-Wl,-rpath,$libdir" "-Wl,-rpath,@loader_path"
    if gcdir=$(pkg-config --variable=libdir bdw-gc 2>/dev/null); then
        set -- "$@" "-Wl,-rpath,$gcdir"
    fi
fi
exec "$bindir/clang++" -std=c++17 -fno-exceptions -O2 \
    -I"$("$config" --includedir)" "$(dirname "$0")/main.cpp" \
    "$@" -o "$output"
