#include <llvm-c/Analysis.h>
#include <llvm-c/Core.h>
#include <llvm-c/IRReader.h>
#include <llvm-c/Target.h>
#include <llvm-c/TargetMachine.h>
#include <stddef.h>

// One invocation at a time per compiler instance. The result and error string
// are borrowed until the next compile, the input remains owned by the caller.
static LLVMMemoryBufferRef output;
static char *error;

size_t output_size(void) {
    return output ? LLVMGetBufferSize(output) : 0;
}

const char *last_error(void) {
    return error ? error : "failed to create WebAssembly target machine";
}

const char *compile(const char *ir, size_t len) {
    static LLVMTargetRef target;
    const char *triple = "wasm32-unknown-emscripten";
    if (output) {
        LLVMDisposeMemoryBuffer(output);
        output = NULL;
    }
    if (error) {
        LLVMDisposeMessage(error);
        error = NULL;
    }
    if (!target) {
        LLVMInitializeWebAssemblyTargetInfo();
        LLVMInitializeWebAssemblyTarget();
        LLVMInitializeWebAssemblyTargetMC();
        LLVMInitializeWebAssemblyAsmPrinter();
        if (LLVMGetTargetFromTriple(triple, &target, &error))
            return NULL;
    }
    LLVMContextRef ctx = LLVMContextCreate();
    LLVMModuleRef module = NULL;
    LLVMTargetMachineRef machine = NULL;
    LLVMMemoryBufferRef input =
        LLVMCreateMemoryBufferWithMemoryRangeCopy(ir, len, "input.ll");
    // LLVMParseIRInContext consumes input, on success or failure.
    if (LLVMParseIRInContext(ctx, input, &module, &error))
        goto done;
    if (LLVMVerifyModule(module, LLVMReturnStatusAction, &error))
        goto done;
    LLVMDisposeMessage(error);
    error = NULL;
    LLVMSetTarget(module, triple);
    machine = LLVMCreateTargetMachine(target, triple, "generic", "",
        LLVMCodeGenLevelDefault, LLVMRelocPIC, LLVMCodeModelDefault);
    if (!machine)
        goto done;
    if (LLVMTargetMachineEmitToMemoryBuffer(machine, module, LLVMObjectFile,
                                            &error, &output)) {
        if (output)
            LLVMDisposeMemoryBuffer(output);
        output = NULL;
    }
done:
    if (machine)
        LLVMDisposeTargetMachine(machine);
    if (module)
        LLVMDisposeModule(module);
    LLVMContextDispose(ctx);
    return output ? LLVMGetBufferStart(output) : NULL;
}
