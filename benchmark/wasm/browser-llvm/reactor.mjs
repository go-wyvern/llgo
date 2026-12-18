// Minimal capabilities for compiling in-memory LLVM IR. No ambient filesystem,
// environment or process access. Unsupported WASI operations return ENOSYS.
export function instantiateLLVM(module) {
    const wasi = {};
    for (const imp of WebAssembly.Module.imports(module)) {
        if (imp.module !== "wasi_snapshot_preview1" || imp.kind !== "function")
            throw Error("unexpected LLVM import: " + imp.name);
        wasi[imp.name] = () => 52;
    }
    wasi.environ_sizes_get = (count, size) => {
        const dv = new DataView(e.memory.buffer);
        dv.setUint32(count, 0, true);
        dv.setUint32(size, 0, true);
        return 0;
    };
    wasi.environ_get = () => 0;
    wasi.proc_exit = code => { throw Error("LLVM exited: " + code); };
    const e = new WebAssembly.Instance(module, { wasi_snapshot_preview1: wasi }).exports;
    e._initialize();
    return e;
}

export function createCompiler(module) {
    const e = instantiateLLVM(module);
    return {
        memory: e.memory,
        compile(ir) {
            const p = e.malloc(ir.length);
            if (!p) throw Error("LLVM input allocation failed");
            try {
                new Uint8Array(e.memory.buffer, p, ir.length).set(ir);
                const out = e.compile(p, ir.length);
                if (!out) {
                    const msg = new Uint8Array(e.memory.buffer, e.last_error());
                    throw Error(new TextDecoder().decode(msg.subarray(0, msg.indexOf(0))));
                }
                // Subsequent calls release the compiler-owned object buffer.
                return new Uint8Array(e.memory.buffer, out, e.output_size()).slice();
            } finally {
                e.free(p);
            }
        },
    };
}

// Instantiate on first use so the first compile includes runtime startup,
// just as it does for the command-line driver.
export function reactor(module) {
  let instance;
  return input => {
    const start = performance.now();
    instance ??= createCompiler(module);
    const initial = instance.memory.buffer.byteLength;
    const ready = performance.now();
    const data = instance.compile(input);
    const done = performance.now();
    return { data, stats: {
      ms: done - start, mainMs: done - ready, initial,
      capacity: instance.memory.buffer.byteLength, bytes: data.length,
    }};
  };
}
