#include <llvm-c/Analysis.h>
#include <llvm-c/Core.h>
#include <llvm-c/ExecutionEngine.h>
#include <llvm-c/IRReader.h>
#include <llvm-c/Target.h>
#include <string.h>
#include <stdint.h>
#include <stddef.h>

// Trusted, standalone IR only. Every load replaces the previous interpreter.
static LLVMContextRef ctx;
static LLVMExecutionEngineRef engine;
static LLVMValueRef entry;
static char *error;

const char *last_error(void) {
    return error ? error : "";
}

void unload(void) {
    if (engine)
        LLVMDisposeExecutionEngine(engine);
    if (ctx)
        LLVMContextDispose(ctx);
    if (error)
        LLVMDisposeMessage(error);
    engine = NULL;
    ctx = NULL;
    entry = NULL;
    error = NULL;
}

int load(const char *ir, size_t len) {
    unload();
    LLVMLinkInInterpreter();
    ctx = LLVMContextCreate();
    LLVMModuleRef module;
    LLVMMemoryBufferRef input =
        LLVMCreateMemoryBufferWithMemoryRangeCopy(ir, len, "input");
    // LLVMParseIRInContext consumes input for both textual and binary IR.
    if (LLVMParseIRInContext(ctx, input, &module, &error))
        return 0;
    if (LLVMVerifyModule(module, LLVMReturnStatusAction, &error)) {
        LLVMDisposeModule(module);
        return 0;
    }
    LLVMDisposeMessage(error);
    error = NULL;
    if (strncmp(LLVMGetTarget(module), "wasm32-", 7) != 0 ||
        LLVMPointerSize(LLVMGetModuleDataLayout(module)) != sizeof(void *)) {
        LLVMDisposeModule(module);
        error = LLVMCreateMessage("expected a wasm32 module");
        return 0;
    }
    LLVMValueRef fn = LLVMGetNamedFunction(module, "main.Step");
    LLVMTypeRef i32 = LLVMInt32TypeInContext(ctx);
    if (!fn || LLVMIsDeclaration(fn) ||
        LLVMGlobalGetValueType(fn) != LLVMFunctionType(i32, &i32, 1, 0)) {
        LLVMDisposeModule(module);
        error = LLVMCreateMessage("expected a definition of i32 @main.Step(i32)");
        return 0;
    }
    // The interpreter takes ownership of module, including on failure.
    if (LLVMCreateInterpreterForModule(&engine, module, &error))
        return 0;
    entry = fn;
    return 1;
}

int32_t step(int32_t seed) {
    if (!entry)
        __builtin_trap();
    LLVMGenericValueRef arg =
        LLVMCreateGenericValueOfInt(LLVMInt32TypeInContext(ctx), (uint32_t)seed, 0);
    LLVMGenericValueRef result = LLVMRunFunction(engine, entry, 1, &arg);
    int32_t value = (int32_t)LLVMGenericValueToInt(result, 0);
    LLVMDisposeGenericValue(result);
    LLVMDisposeGenericValue(arg);
    return value;
}

// EngineBuilder probes dlopen(NULL) to resolve symbols in the current program.
// This WASI module is statically linked and has no dynamic host symbols.
void *__wrap_dlopen(const char *name, int flags) {
    static char self;
    (void)flags;
    return name ? NULL : &self;
}
