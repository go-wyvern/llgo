
// Installed only by a GoJS host built with llgo.dylink. Use raw WebAssembly
// exports here. Emscripten's JS wrappers cannot preserve a suspended Go frame.
globalThis.Go.prototype._installDynamicModules = function(host) {
    if (globalThis.__llgoDynamic) throw new Error("LLGo: another dynamic host is active");
    const table = host.__indirect_function_table;
    const free = [];
    const address = n => new WebAssembly.Global({value:"i32", mutable:true}, n);
    // Keep the host's own function address when a side module takes the
    // address of an import. Two slots for one function break code tokens.
    const symbols = new Map();
    for (let i = 1; i < table.length; i++) {
        const fn = table.get(i);
        if (fn && !symbols.has(fn)) symbols.set(fn, i);
    }
    function functionIndex(fn) {
        if (!symbols.has(fn)) {
            const i = table.grow(1);
            table.set(i, fn);
            symbols.set(fn, i);
        }
        return symbols.get(fn);
    }

    function load(bytes, memoryBase, count, align) {
        const mod = new WebAssembly.Module(bytes);
        const env = Object.create(null), data = Object.create(null), funcs = Object.create(null);
        // LLGo emits weak ODR descriptors in each object. Prefer the
        // host's canonical type address. Unmatched types and functions
        // belong to this instance and are fixed up after instantiation.
        const local = new Set(WebAssembly.Module.exports(mod).map(e => e.name));
        const pending = [];
        let functions = 0;
        for (const {module, name, kind} of WebAssembly.Module.imports(mod)) {
            if (module === "env" && (name === "__memory_base" || name === "__table_base")) continue;
            const value = host[name];
            if ((module === "GOT.mem" || module === "GOT.func") && local.has(name) &&
                (value === undefined || name.startsWith("main.") || name.includes("_llgo_main."))) {
                const slot = address(0);
                if (module === "GOT.func") { funcs[name] = slot; functions++; }
                else data[name] = slot;
                pending.push({module, name, slot});
                continue;
            }
            if (value === undefined) throw new Error("LLGo: missing host symbol " + name);
            if (module === "env") env[name] = value;
            else if (module === "GOT.mem" && kind === "global") data[name] = address(value.value);
            else if (module === "GOT.func" && kind === "global") funcs[name] = address(functionIndex(value));
            else throw new Error("LLGo: unsupported module import " + module + "." + name);
        }
        const size = count + 2 + functions;
        const match = free.findIndex(r => r.size >= size && !(r.base % align));
        const range = match >= 0 ? free.splice(match, 1)[0] :
            {base: Math.ceil(table.grow(size + align - 1) / align) * align, size};
        const close = () => {
            for (let i = 0; i < range.size; i++) table.set(range.base + i, null);
            free.push(range);
        };
        try {
            env.__memory_base = memoryBase;
            env.__table_base = range.base;
            const {exports} = new WebAssembly.Instance(mod, {env, "GOT.mem":data, "GOT.func":funcs});
            let next = range.base + count + 2;
            for (const {module, name, slot} of pending) {
                if (module === "GOT.mem") slot.value = memoryBase + exports[name].value;
                else {
                    table.set(next, exports[name]);
                    slot.value = next++;
                }
            }
            exports.__wasm_apply_data_relocs?.();
            const entry = range.base + count;
            table.set(entry, exports["main.init"]);
            table.set(entry + 1, exports["main.main"]);
            return {entry, close};
        } catch (err) {
            close();
            throw err;
        }
    }
    globalThis.__llgoDynamic = load;
    this._exitPromise.then(() => { if (globalThis.__llgoDynamic === load) delete globalThis.__llgoDynamic; });
};
