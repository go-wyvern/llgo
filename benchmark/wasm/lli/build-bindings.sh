#!/usr/bin/env bash
# From benchmark/wasm/lli, run bash build-bindings.sh "$sdk" "$out".
# Use "$out/llvm-wasm" in go.work and add "$out"/bindings/*.o to liblli-compiler.a.
set -euo pipefail
sdk=$1
out=$2
d=$(GOWORK=off go list -m -f '{{.Dir}}' github.com/xgo-dev/llvm)
test -f "$d/IRBindings.cpp"
python3 "$(dirname "$0")/testdata/build-bindings.py" "$d" "$sdk" "$out/llvm-wasm"

mkdir -p "$out/bindings"
flags=(--target=wasm32-wasip1 --sysroot="$sdk/wasi-sysroot-33.0+m" -Oz -I"$sdk/package/out/include")
for file in IRBindings.cpp IntrinsicBindings.cpp SupportBindings.cpp TargetBindings.cpp backports.cpp transforms.cpp; do
    clang++ "${flags[@]}" -DNDEBUG -fno-exceptions -fno-rtti -std=c++17 \
        -c "$d/$file" -o "$out/bindings/$file.o"
done
clang "${flags[@]}" -c "$d/deprecated.c" -o "$out/bindings/deprecated.c.o"
