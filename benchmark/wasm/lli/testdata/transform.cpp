#include "pass.h"
#include "wasm-binary.h"
#include <string_view>
#include <unordered_set>

// The caller holds the compiler lock until it has copied the result.
static wasm::BufferWithRandomAccess buffer;

extern "C" void llgo_release_wasm() {
    wasm::BufferWithRandomAccess().swap(buffer);
}

extern "C" void llgo_release_linked();

// Only called on the object just linked by our LLD.
extern "C" const char *llgo_asyncify(const char *data, size_t *size,
                                    const char *leaves, size_t length, uint32_t *count, uint32_t editable) {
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
    // Keep all indirect calls and every unknown import in Asyncify's graph.
    // Match the exact base name here. Go symbols can contain wildcards and
    // commas, so they cannot safely be passed as an Asyncify pattern list.
    *count = 0;
    const wasm::Name env("env"), sync("llgo_sync");
    if (length) {
        for (auto& f : module.functions) {
            if (f->imported() && f->module != env) {
                length = 0;
                break;
            }
        }
    }
    if (length) {
        std::unordered_set<std::string_view> names;
        std::string_view rest(leaves, length);
        while (!rest.empty()) {
            auto end = rest.find('\0');
            names.insert(rest.substr(0, end));
            if (end == rest.npos)
                break;
            rest.remove_prefix(end + 1);
        }
        for (auto& f : module.functions) {
            if (f->imported() && names.contains(f->base.toString())) {
                f->module = sync;
                ++*count;
            }
        }
        if (*count)
            options.arguments["asyncify-imports"] = "env.*";
    }
    if (editable) {
        // A new body could suspend even when the previous one could not.
        // Propagate that fact through callers in the base, before caching.
        std::string entries;
        for (auto& ex : module.exports) {
            if (ex->kind == wasm::ExternalKind::Function) {
                if (!entries.empty())
                    entries += ',';
                entries += ex->getInternalName()->toString();
            }
        }
        options.arguments["asyncify-addlist"] = entries;
        options.arguments["asyncify-propagate-addlist"] = "1";
    }
    wasm::PassRunner runner(&module, options);
    // Native packages can have hundreds of identical promoted-method
    // wrappers. Deduplicate before instrumenting their control flow.
    // Editable symbols require independent code slots even when identical.
    if (!editable)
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
    if (*count) {
        for (auto& f : module.functions) {
            if (f->imported() && f->module == sync)
                f->module = env;
        }
    }
    buffer.clear();
    wasm::WasmBinaryWriter writer(&module, buffer, options);
    writer.setNamesSection(false);
    writer.write();
    *size = buffer.size();
    return reinterpret_cast<const char *>(buffer.data());
}
