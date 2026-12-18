import { interpreter } from "./interpreter.mjs";

// Use a fresh Go runtime per source file. Keep the VM alive across calls.
async function ixgo(module, src) {
  await import("./build/wasm_exec.js");
  globalThis.ixgoReady = false;
  globalThis.ixgoSource = new TextDecoder().decode(src);
  const go = new Go();
  const instance = new WebAssembly.Instance(module, go.importObject);
  void go.run(instance);
  if (!globalThis.ixgoReady || go.exited) throw Error("ixgo failed to initialize");
  return instance.exports.step;
}

const seeds = [0, 42, 30746682, -1];
const expected = {
  sand: [-396654692, 1382999673, -1017171869, -939482626],
  materials: [-508532640, 189339461, 1269130639, -677973574],
};

function measure(step, inputs, answers, batch) {
  const elapsed = [];
  for (let i = 0; i < inputs.length; ++i) {
    let result = 0;
    const start = performance.now();
    for (let j = 0; j < batch; ++j) result = step(inputs[i]);
    const ms = (performance.now() - start) / batch;
    if (result !== answers[i]) throw Error("wrong result at seed " + inputs[i] + ": " + result);
    if (i >= 16) elapsed.push(ms);
  }
  elapsed.sort((a, b) => a - b);
  const quantile = q => elapsed[Math.ceil(q * elapsed.length) - 1];
  return {
    samples: elapsed.length, batch,
    p50: quantile(0.50), p95: quantile(0.95), max: quantile(1),
    overBudget: elapsed.filter(ms => ms > 1000 / 60).length,
  };
}

export async function compare(read) {
  const [lliModule, ixgoModule] = await Promise.all(
    ["interpreter.wasm", "ixgo.wasm"].map(async file => WebAssembly.compile(await read(file)))
  );
  const results = {};
  const inputs = [...seeds, ...Array.from({length: 76}, (_, i) => Math.imul(i + 1, 0x9e3779b1))];
  for (const [name, known] of Object.entries(expected)) {
    const [src, bc, wasm] = await Promise.all([".txt", ".bc", ".wasm"].map(ext => read(name + ext)));
    const compiled = (await WebAssembly.instantiate(wasm)).instance.exports["main.Step"];
    const answers = inputs.map(seed => compiled(seed));
    if (!known.every((v, i) => v === answers[i])) throw Error("invalid compiled reference: " + name);
    const vm = interpreter(lliModule);
    vm.load(bc);
    const run = await ixgo(ixgoModule, src);
    results[name] = {
      bitcodeBytes: bc.length,
      compiled: measure(compiled, inputs, answers, 256),
      lli: measure(vm.step, inputs, answers, 1),
      ixgo: measure(run, inputs, answers, 1),
    };
    vm.unload();
  }
  return results;
}
