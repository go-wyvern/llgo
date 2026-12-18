// Classic worker: the generated loader publishes Go on globalThis.
importScripts("./host/wasm_exec.js");

onmessage = async ({ data }) => {
  try {
    globalThis.image = data;
    let output = "";
    globalThis.fs.writeSync = (_, buffer) => {
      output += new TextDecoder().decode(buffer);
      return buffer.byteLength;
    };
    const go = new Go();
    const { instance } = await WebAssembly.instantiateStreaming(fetch("./host/host.wasm"), go.importObject);
    const code = await go.run(instance);
    if (code !== 0 || !globalThis.ranIR || output.trim() !== "1564431467") {
      throw Error("RunIR failed: " + code + " " + output);
    }
    postMessage({ output: output.trim() });
  } catch (error) {
    postMessage({ error: String(error.stack || error) });
  }
};
