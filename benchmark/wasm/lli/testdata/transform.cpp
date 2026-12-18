#include "pass.h"
#include "wasm-binary.h"

// The caller holds the compiler lock until it has copied the result.
static wasm::BufferWithRandomAccess buffer;

extern "C" void llgo_release_wasm() {
    wasm::BufferWithRandomAccess().swap(buffer);
}

extern "C" void llgo_release_linked();

// Only called on the object just linked by our LLD.
extern "C" const char *llgo_asyncify(const char *data, size_t *size) {
    wasm::Module module;
    module.features.setMutableGlobals();
    module.features.setExceptionHandling();
    module.features.setSignExt();
    module.features.setTruncSat();
    module.features.setBulkMemory();
    module.features.setReferenceTypes();
    module.features.setMultivalue();
    std::vector<char> input(data, data + *size);
    llgo_release_linked();
    wasm::WasmBinaryReader reader(module, module.features, input);
    reader.setDebugInfo(false);
    reader.read();
    wasm::PassOptions options;
    options.arguments["asyncify-import-globals"] = "1";
    wasm::PassRunner runner(&module, options);
    // Native packages can have hundreds of identical promoted-method
    // wrappers. Deduplicate before instrumenting their control flow.
    runner.add("duplicate-function-elimination");
    runner.add("asyncify");
    // Asyncify introduces state tests and branches around suspending calls.
    // Fold redundant operations before assigning the final locals.
    runner.add("optimize-instructions");
    runner.add("remove-unused-brs");
    runner.add("simplify-locals");
    runner.add("vacuum");
    runner.add("reorder-locals");
    runner.run();
    buffer.clear();
    wasm::WasmBinaryWriter writer(&module, buffer, options);
    writer.setNamesSection(false);
    writer.write();
    *size = buffer.size();
    return reinterpret_cast<const char *>(buffer.data());
}
