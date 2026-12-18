import { compile, driver, verify, workload } from "./compiler.mjs";

const now = () => performance.now();
const base = "./node_modules/browsercc/dist/";
async function fetchOK(path) {
  const response = await fetch(path);
  if (!response.ok) throw Error(path + ": HTTP " + response.status);
  return response;
}

async function run({ lean, once }) {
  const text = await (await fetchOK("./testdata/mix.ll")).text();
  const scales = [1, 100, 1000];
  if (once !== null && !scales.includes(once)) throw Error("Invalid single-run scale");
  const inputs = (once ? [once] : scales).map(n => [n, workload(text, n)]);
  const repeats = once ? 0 : 5;
  const start = now();
  const names = [lean ? "compiler" : "clang", "lld"];
  const binaries = await Promise.all(names.map(async name => {
    const direct = name === "compiler";
    const [glue, bytes] = await Promise.all([
      import(direct ? "./reactor.mjs" : base + name + ".js"),
      fetchOK(direct ? "./build/compiler.wasm" : base + name + ".wasm").then(r => r.arrayBuffer()),
    ]);
    return { name, glue, bytes };
  }));
  const loaded = now();
  const tools = {};
  await Promise.all(binaries.map(async tool => {
    const module = await WebAssembly.compile(tool.bytes);
    if (tool.name === "compiler") {
      tools.codegen = tool.glue.reactor(module);
    } else {
      tools[tool.name === "clang" ? "codegen" : "lld"] = driver(tool.glue.default, module, tool.name);
    }
    tool.bytes = null;
  }));
  const ready = now();
  const assets = performance.getEntriesByType("resource")
    .filter(r => /browsercc\/dist|reactor\.mjs|compiler\.wasm/.test(r.name))
    .map(r => ({ name: r.name.split("/").pop(), bytes: r.decodedBodySize, gzip: r.encodedBodySize }));
  const timings = { load: loaded - start, prepare: ready - loaded };
  const rows = [];
  let image;
  for (const [count, input] of inputs) {
    postMessage({ progress: "Compiling " + count + " kernel(s)" });
    const runs = [];
    const begin = performance.timeOrigin + now();
    for (let i = 0; i <= repeats; i++) {
      const { bytes, ...sample } = await compile(tools, input);
      const t = now();
      sample.value = verify(bytes, count);
      sample.verify = now() - t;
      if (!image) {
        timings.firstResult = now() - start;
        image = bytes;
      }
      runs.push(sample);
    }
    rows.push({ count, bytes: input.length, begin, end: performance.timeOrigin + now(), runs });
  }
  return { assets, timings, rows, image, lean };
}

onmessage = async ({ data }) => {
  try {
    const result = await run(data);
    postMessage(result, [result.image.buffer]);
  } catch (error) {
    postMessage({ error: String(error.stack || error) });
  }
};
