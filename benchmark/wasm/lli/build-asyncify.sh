#!/usr/bin/env bash
# Compile just the LLGo Asyncify pipeline. Called by build-host.sh.
set -euo pipefail
out=$1
src="$out/binaryen-llgo-v132.3"
obj="$out/asyncify"
mkdir -p "$obj"
if [[ ! -f "$src.tar.gz" ]]; then
    curl -fL --retry 3 -o "$src.tar.gz.tmp" \
        https://codeload.github.com/xgo-dev/binaryen/tar.gz/refs/tags/llgo-v132.3
    mv "$src.tar.gz.tmp" "$src.tar.gz"
fi
echo "14cef65b9a2278d1c79d6fc47f1b06b6ba3c7bdb3ca6925884c70add9113eb6c  $src.tar.gz" | shasum -a 256 -c -
tar -xzf "$src.tar.gz" -C "$out"

# The default registry references every optimizer and command-line tool.
# Keep the Asyncify prerequisites and a small local cleanup pipeline.
sed '/^void PassRegistry::registerPasses() {/,/^}/c\
void PassRegistry::registerPasses() {\
  registerPass("duplicate-function-elimination", "duplicate-function-elimination", createDuplicateFunctionEliminationPass);\
  registerPass("optimize-instructions", "optimize-instructions", createOptimizeInstructionsPass);\
  registerPass("remove-unused-brs", "remove-unused-brs", createRemoveUnusedBrsPass);\
  registerPass("simplify-locals", "simplify-locals", createSimplifyLocalsPass);\
  registerPass("vacuum", "vacuum", createVacuumPass);\
  registerPass("reorder-locals", "reorder-locals", createReorderLocalsPass);\
  registerPass("asyncify", "asyncify", createAsyncifyPass);\
  registerPass("flatten", "flatten", createFlattenPass);\
  registerPass("dce", "dce", createDeadCodeEliminationPass);\
}
' "$src/src/passes/pass.cpp" >"$obj/register.cpp"

export src obj
for file in "$obj"/register.cpp testdata/transform.cpp "$src"/src/asmjs/shared-constants.cpp \
    "$src"/src/passes/{Asyncify,Flatten,DeadCodeElimination,Print}.cpp \
    "$src"/src/passes/{DuplicateFunctionElimination,OptimizeInstructions,RemoveUnusedBrs,SimplifyLocals,Vacuum,ReorderLocals}.cpp \
    "$src"/src/{wasm,ir,support}/*.cpp; do
    case "$file" in
        */suffix_tree*|*/command-line.cpp) continue ;;
    esac
    printf '%s\0' "$file"
done | xargs -0 -P "${JOBS:-4}" -n 1 bash -c '
    em++ -Oz -DNDEBUG -std=c++20 -fno-rtti -sSUPPORT_LONGJMP=wasm \
        -I"$src/src" -I"$src/third_party/FP16/include" -I"$src/third_party/llvm-project/include" \
        -c "$1" -o "$obj/${1##*/}.o"
' compile
