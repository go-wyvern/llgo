// LLVM and LLD are compiled against the same WASI libc++ headers. Only a C
// interface crosses into the LLGo host.
#include "llvm-c/Analysis.h"
#include "llvm-c/Core.h"
#include "llvm-c/Error.h"
#include "llvm-c/Support.h"
#include "llvm-c/Target.h"
#include "llvm-c/TargetMachine.h"
#include "llvm-c/Transforms/PassBuilder.h"
#include "lld/Common/CommonLinkerContext.h"
#include "lld/Common/Driver.h"
#include "llvm/ADT/SmallString.h"
#include "llvm/Support/CommandLine.h"
#include "llvm/Support/FileOutputBuffer.h"
#include "llvm/Support/raw_ostream.h"

#include "llvm/IR/Constants.h"
#include "llvm/IR/Module.h"
#include <vector>

// Editable definitions must look opaque to their callers, even to LLVM
// passes that infer attributes or fold calls without inlining. Substitute
// declarations until the optimizer finishes, then bind calls back before
// object emission. No trampoline or second instance is needed at runtime.
namespace {
struct Editable {
    std::vector<std::string> exports;
    std::vector<std::pair<std::string, std::string>> declarations;

    void publish(llvm::GlobalValue &v) {
        v.setLinkage(llvm::GlobalValue::ExternalLinkage);
        v.setVisibility(llvm::GlobalValue::DefaultVisibility);
        v.setDSOLocal(false);
        v.setUnnamedAddr(llvm::GlobalValue::UnnamedAddr::None);
        exports.emplace_back("--export=" + v.getName().str());
    }

    bool isolate(llvm::Module &m, llvm::StringRef list) {
        while (!list.empty()) {
            auto split = list.split('\0');
            list = split.second;
            auto *f = m.getFunction(split.first);
            if (!f || f->isDeclaration())
                return false;
            publish(*f);
            auto *decl = llvm::Function::Create(f->getFunctionType(),
                llvm::GlobalValue::ExternalLinkage, "__llgo_edit_call", m);
            decl->setCallingConv(f->getCallingConv());
            f->replaceAllUsesWith(decl);
            declarations.emplace_back(f->getName().str(), decl->getName().str());

            // Use a named GOT import for the frame map. The name includes
            // every bitmap word. A different layout cannot resolve to the
            // previous function's map when stitching the new body.
            auto *g = m.getNamedGlobal(f->getName().str() + "$gcmap");
            if (!g || !g->hasInitializer())
                continue;
            std::string name = g->getName().str();
            auto *init = g->getInitializer();
            if (!init->getType()->isStructTy())
                return false;
            for (unsigned i = 0; i < init->getType()->getStructNumElements(); ++i) {
                auto *word = llvm::dyn_cast_or_null<llvm::ConstantInt>(init->getAggregateElement(i));
                if (!word || word->getBitWidth() != 32)
                    return false;
                name += "." + std::to_string(word->getZExtValue());
            }
            g->setName(name);
            publish(*g);
        }
        return true;
    }

    bool bind(llvm::Module &m) {
        for (const auto &pair : declarations) {
            auto *f = m.getFunction(pair.first);
            if (!f || f->isDeclaration())
                return false;
            if (auto *decl = m.getFunction(pair.second)) {
                decl->replaceAllUsesWith(f);
                decl->eraseFromParent();
            }
            // LLGo names immutable boxes and string bytes by a digest of
            // their contents. Publish only constants used by an editable
            // body, so the patch can refer to them without private offsets.
            // A new constant still needs a new base with its data segment.
            for (auto &block : *f) {
                for (auto &inst : block) {
                    for (auto &operand : inst.operands()) {
                        auto *g = llvm::dyn_cast<llvm::GlobalVariable>(operand.get());
                        if (g && g->isConstant() && g->hasInitializer() && g->hasLocalLinkage() &&
                            (g->getName().starts_with("_llgo_ifacebox$") ||
                             g->getName().starts_with("__llgo_noscan_string$")))
                            publish(*g);
                    }
                }
            }
        }
        return true;
    }
};
} // namespace

LLD_HAS_DRIVER(wasm)

// Let LLD populate the final byte buffer directly, including relocations.
static std::vector<char> output;

namespace lld::wasm {
class LinkedOutput final : public llvm::FileOutputBuffer {
public:
    LinkedOutput() : FileOutputBuffer("-") {}
    uint8_t *getBufferStart() const override {
        return reinterpret_cast<uint8_t *>(output.data());
    }
    uint8_t *getBufferEnd() const override { return getBufferStart() + output.size(); }
    size_t getBufferSize() const override { return output.size(); }
    llvm::Error commit() override { return llvm::Error::success(); }
};

std::unique_ptr<llvm::FileOutputBuffer> llgoOutputBuffer(uint64_t size) {
    if (size > output.max_size())
        return nullptr;
    output.resize(size);
    return std::make_unique<LinkedOutput>();
}
} // namespace lld::wasm

extern "C" {
// The WASI and Emscripten libraries use different C++ ABIs. Release the
// link buffer here, in the same translation unit that allocated it.
void llgo_release_linked() {
    std::vector<char>().swap(output);
}

const char *llgo_codegen(const char *ir, size_t len);
const char *llgo_codegen_error();
size_t llgo_codegen_size();

// One synchronous link at a time. The backend owns this buffer until the
// next compile. LLD borrows it for the lifetime of CommonLinkerContext.
static const char *object;
static size_t objectSize;

const char *llgo_lld_input(size_t *size) {
    *size = objectSize;
    return object;
}

static const char *linkObject(const char *input, size_t len, bool native, size_t *size,
                              Editable *edits = nullptr, bool patch = false) {
    static llvm::SmallString<0> diagnostics;
    object = input;
    objectSize = len;
    output.clear();
    diagnostics.clear();
    // Native LLGo imports the shared GC chain and other external data.
    // Script-ABI modules also publish callbacks for lookup by name.
    std::vector<const char *> args = {
        "wasm-ld", "--experimental-pic", "-shared", "--no-entry",
        native ? "--allow-undefined" : "--import-undefined",
        "--gc-sections", "--threads=1", "--error-limit=0",
        "--export-if-defined=main.$llgo.edit.i", "--export-if-defined=main.$llgo.edit.f",
        "script.o", "-o", "-"
    };
    if (!patch) {
        args.push_back("--export=main.init");
        args.push_back("--export=main.main");
    }
    if (!native)
        args.push_back("--export-dynamic");
    if (edits) {
        for (auto &arg : edits->exports)
            args.push_back(arg.c_str());
    }
    llvm::raw_svector_ostream err(diagnostics);
    auto argv = llvm::ArrayRef(args);
    bool ok = lld::wasm::link(argv, llvm::nulls(), err, false, false);
    lld::CommonLinkerContext::destroy();
    object = nullptr;
    objectSize = 0;
    if (!ok || output.empty()) {
        llgo_release_linked();
        return diagnostics.empty() ? "LLD produced no output" : diagnostics.c_str();
    }
    *size = output.size();
    return output.data();
}

// Return borrowed bytes and a nonzero size on success, or a diagnostic
// and size zero on failure. Asyncify consumes the successful result.
const char *llgo_compile_wasm(const char *ir, size_t len, size_t *size) {
    *size = 0;
    const char *input = llgo_codegen(ir, len);
    if (!input)
        return llgo_codegen_error();
    return linkObject(input, llgo_codegen_size(), false, size);
}

double emscripten_get_now();

static unsigned definitions(LLVMModuleRef mod) {
    unsigned count = 0;
    for (auto f = LLVMGetFirstFunction(mod); f; f = LLVMGetNextFunction(f))
        count += !LLVMIsDeclaration(f);
    return count;
}

// The caller retains ownership of the module. Optimize it in place, then
// pass the resulting PIC object to LLD without writing a temporary file.
const char *llgo_compile_native(LLVMModuleRef mod, size_t *size, double *profile, unsigned level,
                                const char *names, size_t length, unsigned patch) {
    static std::string diagnostic;
    static LLVMTargetRef target;
    const char *triple = "wasm32-unknown-emscripten";
    char *msg = nullptr;
    *size = 0;
    if (!mod)
        return "missing native LLGo module";
    // All levels must drop unreachable metadata referring to private
    // methods that are deliberately not exported by the runtime host.
    static const char *pipelines[] = {
        "globaldce,default<O0>", "globaldce,default<O1>", "globaldce,default<O2>"
    };
    static const LLVMCodeGenOptLevel levels[] = {
        LLVMCodeGenLevelNone, LLVMCodeGenLevelLess, LLVMCodeGenLevelDefault
    };
    if (level > 2)
        return "invalid Wasm optimization level";
    // Optional output layout matches llivm.Profile. Never retain Go pointers.
    double start = 0;
    if (profile) {
        profile[0] = definitions(mod);
        start = emscripten_get_now();
    }
    auto failure = [&]() {
        diagnostic = msg ? msg : "WebAssembly code generation failed";
        LLVMDisposeMessage(msg);
        return diagnostic.c_str();
    };
    if (!target) {
        LLVMInitializeWebAssemblyTargetInfo();
        LLVMInitializeWebAssemblyTarget();
        LLVMInitializeWebAssemblyTargetMC();
        LLVMInitializeWebAssemblyAsmPrinter();
        if (LLVMGetTargetFromTriple(triple, &target, &msg))
            return failure();
    }
    Editable edits;
    if (length && !edits.isolate(*llvm::unwrap(mod), llvm::StringRef(names, length)))
        return "could not isolate editable functions";
    LLVMSetTarget(mod, triple);
    if (LLVMVerifyModule(mod, LLVMReturnStatusAction, &msg))
        return failure();
    LLVMDisposeMessage(msg);
    msg = nullptr;

    // LLD resets LLVM command-line options on every link. Reapply native
    // exception handling for each module, including after a failed compile.
    llvm::cl::ResetAllOptionOccurrences();
    const char *args[] = {"llgo", "-wasm-enable-sjlj", "-wasm-enable-eh"};
    LLVMParseCommandLineOptions(3, args, "");
    const char *features = "+mutable-globals,+exception-handling,+multivalue,+reference-types";
    auto machine = LLVMCreateTargetMachine(target, triple, "generic", features,
        levels[level], LLVMRelocPIC, LLVMCodeModelDefault);
    if (!machine)
        return "cannot create WebAssembly target machine";
    auto opts = LLVMCreatePassBuilderOptions();
    if (profile) {
        profile[1] = emscripten_get_now() - start;
        start = emscripten_get_now();
    }
    auto error = LLVMRunPasses(mod, pipelines[level], machine, opts);
    LLVMDisposePassBuilderOptions(opts);
    if (error) {
        char *text = LLVMGetErrorMessage(error);
        diagnostic = text;
        LLVMDisposeErrorMessage(text);
        LLVMDisposeTargetMachine(machine);
        return diagnostic.c_str();
    }
    if (profile) {
        profile[2] = emscripten_get_now() - start;
        profile[3] = definitions(mod);
        start = emscripten_get_now();
    }
    if (!edits.bind(*llvm::unwrap(mod))) {
        LLVMDisposeTargetMachine(machine);
        return "could not restore editable functions";
    }
    LLVMMemoryBufferRef obj = nullptr;
    bool failed = LLVMTargetMachineEmitToMemoryBuffer(machine, mod, LLVMObjectFile, &msg, &obj);
    LLVMDisposeTargetMachine(machine);
    if (failed) {
        if (obj)
            LLVMDisposeMemoryBuffer(obj);
        return failure();
    }
    if (profile) {
        profile[4] = emscripten_get_now() - start;
        profile[5] = LLVMGetBufferSize(obj);
        start = emscripten_get_now();
    }
    const char *result = linkObject(LLVMGetBufferStart(obj), LLVMGetBufferSize(obj), true, size, &edits, patch);
    LLVMDisposeMemoryBuffer(obj);
    if (profile) {
        profile[6] = emscripten_get_now() - start;
        profile[7] = *size;
    }
    return result;
}
}
