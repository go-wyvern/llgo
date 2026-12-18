#include "pass.h"
#include "wasm-binary.h"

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
    runner.add("simplify-locals");
    runner.add("vacuum");
    runner.add("reorder-locals");
    runner.run();
    static wasm::BufferWithRandomAccess buffer;
    buffer.clear();
    wasm::WasmBinaryWriter writer(&module, buffer, options);
    writer.setNamesSection(false);
    writer.write();
    *size = buffer.size();
    return reinterpret_cast<const char *>(buffer.data());
}
