// The input is post-ABI LLGo IR. No Go frontend or native compiler is
// involved once the benchmark starts.
const now = () => performance.now();
const triple = "wasm32-unknown-emscripten";
const cc = ["-cc1", "-triple", triple, "-x", "ir", "-emit-obj", "-O2",
  "-mrelocation-model", "pic", "-o", "script.o", "script.ll"];
const ld = ["--experimental-pic", "-shared", "--no-entry", "--allow-undefined",
  "--export=main.init", "--export=main.main", "--export=main.Mix",
  "--export-dynamic", "--gc-sections", "script.o", "-o", "script.wasm"];

// Vary a constant in each copy. Keep every kernel live across both LLVM
// optimisation and LLD section GC. The entry point remains unchanged.
export function workload(text, functions) {
  const body = text.match(/^define i32 @main\.Mix\([\s\S]*?^}/m)?.[0];
  if (!body?.includes("add i32 %13, %3") || !Number.isSafeInteger(functions) || functions < 1 || functions > 1000) {
    throw Error("Invalid LLGo fixture or scale");
  }
  const blocks = [text];
  for (let i = 1; i < functions; i++) {
    blocks.push(body.replace("@main.Mix", "@main.Mix" + i)
      .replace("add i32 %13, %3", "add i32 %13, " + i));
  }
  return new TextEncoder().encode(blocks.join("\n"));
}

// Keep compiled tool code, not the process state of a completed cc1/LLD
// invocation. Both Emscripten drivers assume one callMain per instance.
export function driver(factory, module, tool) {
  return async input => {
    const start = now();
    const clang = tool === "clang";
    const diagnostics = [];
    let memory, initial;
    const instance = await factory({
      thisProgram: clang ? "clang" : "wasm-ld",
      printErr: line => diagnostics.push(line),
      instantiateWasm(imports, receive) {
        const instance = new WebAssembly.Instance(module, imports);
        memory = Object.values(instance.exports).find(x => x instanceof WebAssembly.Memory);
        initial = memory.buffer.byteLength;
        receive(instance, module);
        return instance.exports;
      },
    });
    instance.FS.writeFile(clang ? "script.ll" : "script.o", input);
    const ready = now();
    // Emscripten prepends argv[0] to the supplied array.
    const status = instance.callMain((clang ? cc : ld).slice());
    const done = now();
    if (status !== 0) throw Error(tool + " failed: " + diagnostics.join("\n"));
    const data = instance.FS.readFile(clang ? "script.o" : "script.wasm");
    return { data, stats: {
      ms: now() - start, mainMs: done - ready, initial, capacity: memory.buffer.byteLength,
      bytes: data.length, diagnostics,
    }};
  };
}

export async function compile(tools, input) {
  const start = now();
  const object = await tools.codegen(input);
  const output = await tools.lld(object.data);
  return { bytes: output.data, ms: now() - start, codegen: object.stats, link: output.stats };
}

// Verify every result in isolation, even when a full RunIR host was not built.
export function verify(bytes, count) {
  const mod = new WebAssembly.Module(bytes);
  if (WebAssembly.Module.customSections(mod, "dylink.0").length !== 1) {
    throw Error("missing dylink.0");
  }
  const runtime = "github.com/xgo-dev/llgo/runtime/internal/runtime.";
  let printed = "";
  const env = {
    memory: new WebAssembly.Memory({ initial: 2 }),
    __indirect_function_table: new WebAssembly.Table({ initial: 8, element: "anyfunc" }),
    __memory_base: 1024, __table_base: 1,
    [runtime + "PrintUint"]: value => printed += value,
    [runtime + "PrintByte"]: value => printed += String.fromCharCode(value),
  };
  const guard = new WebAssembly.Global({ value: "i32", mutable: true }, 0);
  const { exports } = new WebAssembly.Instance(mod, {
    env, "GOT.mem": { "main.init$guard": guard },
  });
  guard.value = env.__memory_base + exports["main.init$guard"].value;
  exports.__wasm_apply_data_relocs?.();
  exports["main.init"]();
  exports["main.main"]();
  const kernels = Object.keys(exports).filter(k => k.startsWith("main.Mix"));
  if (kernels.length !== count || printed !== "1564431467\n" ||
      exports["main.Mix"](1, 42) !== 11355432) {
    throw Error("incorrect module: " + kernels.length + " kernels, stdout " + printed);
  }
  return printed.trim();
}
