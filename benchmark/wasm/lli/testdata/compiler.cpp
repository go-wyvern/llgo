// LLVM and LLD are compiled against the same WASI libc++ headers. Only a C
// interface crosses into the LLGo host.
#include "lld/Common/CommonLinkerContext.h"
#include "lld/Common/Driver.h"
#include "llvm/ADT/SmallString.h"
#include "llvm/Support/FileOutputBuffer.h"
#include "llvm/Support/raw_ostream.h"

LLD_HAS_DRIVER(wasm)

// Let LLD populate the final byte buffer directly, including relocations.
static llvm::SmallString<0> output;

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
const char *llgo_codegen(const char *ir, size_t len);
const char *llgo_codegen_error();
size_t llgo_codegen_size();

// One synchronous link at a time. The backend owns this buffer until the
// next compile. LLD borrows it for the lifetime of CommonLinkerContext.
static const char *object;

const char *llgo_lld_input(size_t *size) {
    *size = llgo_codegen_size();
    return object;
}

// Return borrowed bytes and a nonzero size on success, or a diagnostic
// and size zero on failure. The caller copies before the next invocation.
const char *llgo_compile_wasm(const char *ir, size_t len, size_t *size) {
    static llvm::SmallString<0> diagnostics;
    *size = 0;
    output.clear();
    diagnostics.clear();
    object = llgo_codegen(ir, len);
    if (!object)
        return llgo_codegen_error();

    const char *args[] = {
        "wasm-ld", "--experimental-pic", "-shared", "--no-entry",
        "--import-undefined", "--export=main.init", "--export=main.main",
        "--export-dynamic", "--gc-sections", "--threads=1", "--error-limit=0",
        "script.o", "-o", "-"
    };
    llvm::raw_svector_ostream err(diagnostics);
    bool ok = lld::wasm::link(args, llvm::nulls(), err, false, false);
    lld::CommonLinkerContext::destroy();
    object = nullptr;
    if (!ok || output.empty())
        return diagnostics.empty() ? "LLD produced no output" : diagnostics.c_str();
    *size = output.size();
    return output.data();
}
}
