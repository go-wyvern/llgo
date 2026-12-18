const fs = require("node:fs");
const assert = require("node:assert/strict");
const path = require("node:path");
const dir = process.argv[2] || "build";
require(path.resolve(dir, "wasm_exec.js"));
const go = new Go();
globalThis.image = new Uint8Array(fs.readFileSync(process.argv[3] || "build/host.bc"));
if (process.argv[4]) globalThis.bundle = new Uint8Array(fs.readFileSync(process.argv[4]));
if (process.argv[5]) globalThis.sideModule = new Uint8Array(fs.readFileSync(process.argv[5]));
if (process.argv[6]) {
    globalThis.compilerInput = new Uint8Array(fs.readFileSync(process.argv[6]));
    globalThis.__llgoIncremental = true;
}
WebAssembly.instantiate(fs.readFileSync(path.join(dir, "host.wasm")), go.importObject)
  .then(({instance}) => go.run(instance))
  .then(code => assert.equal(code, 0))
  .catch(err => { console.error(err); process.exitCode = 1; });
