#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
export LLGO_ROOT="$(cd ../../.. && pwd)"
mkdir -p build
go build -o build/probe .
for case in sand materials; do
    build/probe -wasm -O2 -out "build/$case" "./testdata/$case"
    llc -O3 -filetype=obj "build/$case.bc" -o "build/$case.o"
    wasm-ld --no-entry --strip-all --export=main.Step "build/$case.o" -o "build/$case.wasm"
    cp "testdata/$case/main.go" "build/$case.txt"
done
(cd testdata/ixgo && GOOS=js GOARCH=wasm go build -trimpath -ldflags='-s -w' -o ../../build/ixgo.wasm .)
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" build/wasm_exec.js
