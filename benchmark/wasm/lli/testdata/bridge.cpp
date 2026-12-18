// One trusted module per Wasm instance. All three external functions use the
// same dispatcher, including after LLVM recycles a Function* on a later load.
#include <llvm-c/Analysis.h>
#include <llvm-c/Core.h>
#include <llvm-c/ExecutionEngine.h>
#include <llvm-c/IRReader.h>
#include <llvm-c/Support.h>
#include <llvm-c/Target.h>
#include <llvm/ADT/ArrayRef.h>
#include <llvm/ExecutionEngine/GenericValue.h>
#include <cstdint>
#include <cstring>

namespace llvm { class FunctionType; }
using llvm::GenericValue;

extern "C" uint64_t llgo_lli_dispatch(uint32_t, const char *, uint64_t, uint64_t,
                                      uint64_t, uint64_t, uint64_t);

static GenericValue dispatch(llvm::FunctionType *, llvm::ArrayRef<GenericValue> args) {
    uint64_t a[5] = {};
    for (size_t i = 1; i < args.size(); ++i)
        a[i-1] = args[i].IntVal.getZExtValue();
    auto name = static_cast<const char *>(args[0].PointerVal);
    GenericValue result;
    result.IntVal = llvm::APInt(64, llgo_lli_dispatch(args.size(), name, a[0], a[1], a[2], a[3], a[4]));
    return result;
}

static LLVMContextRef ctx;
struct Worker {
    LLVMModuleRef module;
    LLVMExecutionEngineRef engine;
    bool busy;
    Worker *next;
};
static Worker primary;
static char *error;

static void clearError() {
    if (error) LLVMDisposeMessage(error);
    error = nullptr;
}

static int fail(const char *msg) {
    clearError();
    error = LLVMCreateMessage(msg);
    return 0;
}

static LLVMTypeRef signature(unsigned n, bool host = false) {
    LLVMTypeRef i64 = LLVMInt64TypeInContext(ctx);
    LLVMTypeRef args[6] = {i64, i64, i64, i64, i64, i64};
    if (host) args[0] = LLVMPointerTypeInContext(ctx, 0);
    return LLVMFunctionType(i64, args, n, false);
}

static bool matches(LLVMValueRef fn, unsigned n) {
    return fn && !LLVMIsDeclaration(fn) && LLVMGlobalGetValueType(fn) == signature(n);
}

extern "C" {

const char *llgo_lli_error() { return error; }

void llgo_lli_unload() {
    clearError();
    for (auto w = &primary; w; w = w->next)
        if (w->busy) {
            fail("interpreter still running");
            return;
        }
    while (auto w = primary.next) {
        primary.next = w->next;
        LLVMDisposeExecutionEngine(w->engine);
        delete w;
    }
    if (primary.engine) LLVMDisposeExecutionEngine(primary.engine);
    else if (primary.module) LLVMDisposeModule(primary.module);
    if (ctx) LLVMContextDispose(ctx);
    primary = {};
    ctx = nullptr;
}

int32_t llgo_lli_load(const char *data, uint32_t size) {
    llgo_lli_unload();
    if (error) return 0;
    auto &module = primary.module;
    if (!data || !size) return fail("empty module");
    LLVMLinkInInterpreter();
    ctx = LLVMContextCreate();
    auto buf = LLVMCreateMemoryBufferWithMemoryRangeCopy(data, size, "script");
    if (LLVMParseIRInContext(ctx, buf, &module, &error)) return 0;
    if (LLVMVerifyModule(module, LLVMReturnStatusAction, &error)) return 0;
    clearError();
    if (std::strncmp(LLVMGetTarget(module), "wasm32-", 7) ||
        LLVMPointerSize(LLVMGetModuleDataLayout(module)) != sizeof(void *))
        return fail("expected wasm32 data layout");
    if (!matches(LLVMGetNamedFunction(module, "main.main"), 0))
        return fail("expected i64 @main.main()");
    for (auto g = LLVMGetFirstGlobal(module); g; g = LLVMGetNextGlobal(g))
        if (LLVMIsDeclaration(g)) return fail("unresolved global");
    for (auto f = LLVMGetFirstFunction(module); f; f = LLVMGetNextFunction(f)) {
        if (!LLVMIsDeclaration(f)) continue;
        const char *name = LLVMGetValueName(f);
        unsigned n = !std::strcmp(name, "llgo_invoke") ? 6 :
                     !std::strcmp(name, "llgo_string") ? 2 :
                     !std::strcmp(name, "llgo_closure") ? 5 : 0;
        if (!n || LLVMGlobalGetValueType(f) != signature(n, true))
            return fail("unknown external function or invalid signature");
    }
    for (auto name : {"lle_X_llgo_invoke", "lle_X_llgo_string", "lle_X_llgo_closure"})
        LLVMAddSymbol(name, reinterpret_cast<void *>(&dispatch));
    if (LLVMCreateInterpreterForModule(&primary.engine, module, &error)) {
        module = nullptr; // The engine consumes the module even on failure.
        return 0;
    }
    return 1;
}

// LLVMRunFunction drains the interpreter stack. If a host callback re-enters
// while its caller is suspended, use a second stack in the same Wasm heap.
// Reuse idle interpreters even if callbacks resume in a different order.
static Worker *acquire() {
    auto w = &primary;
    while (w->busy && w->next) w = w->next;
    if (!w->busy) return w;

    auto copy = LLVMCloneModule(primary.module);
    // CloneModule preserves global order. Redirect all uses to the original
    // storage before the new interpreter initializes its own globals.
    auto g = LLVMGetFirstGlobal(primary.module);
    while (auto clone = LLVMGetFirstGlobal(copy)) {
        auto addr = reinterpret_cast<uintptr_t>(LLVMGetPointerToGlobal(primary.engine, g));
        auto word = LLVMConstInt(LLVMInt32TypeInContext(ctx), addr, 0);
        LLVMReplaceAllUsesWith(clone, LLVMConstIntToPtr(word, LLVMTypeOf(clone)));
        LLVMDeleteGlobal(clone);
        g = LLVMGetNextGlobal(g);
    }
    LLVMExecutionEngineRef target;
    if (LLVMCreateInterpreterForModule(&target, copy, &error)) return nullptr;
    w->next = new Worker{copy, target, false, nullptr};
    return w->next;
}

static uint64_t call(const char *name, unsigned n, const uint64_t *args) {
    auto w = acquire();
    if (!w) return 0;
    auto fn = LLVMGetNamedFunction(w->module, name);
    if (!matches(fn, n)) return fail("missing callback or invalid signature");
    LLVMGenericValueRef argv[6];
    for (unsigned i = 0; i < n; ++i)
        argv[i] = LLVMCreateGenericValueOfInt(LLVMInt64TypeInContext(ctx), args[i], 0);
    w->busy = true;
    auto ret = LLVMRunFunction(w->engine, fn, n, argv);
    w->busy = false;
    uint64_t value = LLVMGenericValueToInt(ret, 0);
    LLVMDisposeGenericValue(ret);
    for (unsigned i = 0; i < n; ++i) LLVMDisposeGenericValue(argv[i]);
    return value;
}

uint64_t llgo_lli_run() {
    clearError();
    if (!primary.engine) return fail("no loaded module");
    return call("main.main", 0, nullptr);
}

uint64_t llgo_lli_callback(const char *name, const uint64_t *args) {
    clearError();
    if (!primary.engine || !name || !args) return fail("missing callback arguments or module");
    return call(name, 6, args);
}

// EngineBuilder probes the current process. No external libraries are opened.
void *__wrap_dlopen(const char *name, int) {
    static char self;
    return name ? nullptr : &self;
}
}
