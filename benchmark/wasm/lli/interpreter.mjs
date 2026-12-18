import { instantiateLLVM } from "../browser-llvm/reactor.mjs";

// Callers own the Wasm instance. Each load replaces the active module.
export function interpreter(module) {
  const e = instantiateLLVM(module);
  return {
    memory: e.memory,
    step: e.step,
    unload: e.unload,
    load(bytes) {
      const p = e.malloc(bytes.byteLength);
      if (!p) throw Error("LLVM input allocation failed");
      try {
        new Uint8Array(e.memory.buffer, p, bytes.byteLength).set(bytes);
        if (!e.load(p, bytes.byteLength)) {
          const msg = new Uint8Array(e.memory.buffer, e.last_error());
          throw Error(new TextDecoder().decode(msg.subarray(0, msg.indexOf(0))));
        }
      } finally {
        e.free(p);
      }
    },
  };
}

export async function smoke(read) {
  const [binary, text, bitcode] = await Promise.all(
    ["interpreter.wasm", "smoke.ll", "smoke.bc"].map(read)
  );
  const start = performance.now();
  const vm = interpreter(await WebAssembly.compile(binary));
  const ready = performance.now();
  vm.load(bitcode);
  const loaded = performance.now();
  const check = () => {
    for (const [seed, expected] of [[0, 885233038], [42, 1856684944], [-1, 744478075]]) {
      const got = vm.step(seed);
      if (got !== expected) throw Error("Step(" + seed + ") = " + got);
    }
  };
  check();
  const first = performance.now();
  for (const bad of ["invalid", "define i32 @main.Step(i32 %x) { ret i32 %x }",
    'target datalayout = "e-p:32:32"\ntarget triple = "wasm32-unknown-emscripten"\ndefine i32 @main.Step() { ret i32 0 }']) {
    let rejected = false;
    try { vm.load(new TextEncoder().encode(bad)); } catch (err) {
      if (err instanceof WebAssembly.RuntimeError || !err.message) throw err;
      rejected = true;
    }
    if (!rejected) throw Error("accepted invalid module");
  }
  vm.load(text);
  check();
  vm.load(bitcode);
  check();
  vm.unload();
  return { bytes: binary.length, capacity: vm.memory.buffer.byteLength,
    startupMs: ready - start, loadMs: loaded - ready, threeCallsMs: first - loaded };
}
