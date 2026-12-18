// Serve a closed set of files over loopback. No compilation on this server.
import { readFileSync, existsSync } from "node:fs";
import { createServer } from "node:http";
import { gzipSync } from "node:zlib";

const root = new URL(".", import.meta.url);
const files = new Map();
const types = { html: "text/html", js: "text/javascript", mjs: "text/javascript",
  wasm: "application/wasm", ll: "text/plain" };
function add(path) {
  const data = readFileSync(new URL(path, root));
  const type = types[path.split(".").pop()];
  files.set("/" + path, { type, body: gzipSync(data, { level: 6 }) });
}
for (const path of ["index.html", "worker.mjs", "compiler.mjs", "runir.js", "testdata/mix.ll"]) add(path);
for (const tool of ["clang", "lld"]) {
  for (const ext of [".wasm", ".js"]) add("node_modules/browsercc/dist/" + tool + ext);
}
if (existsSync(new URL("build/compiler.wasm", root))) {
  add("build/compiler.wasm");
  add("reactor.mjs");
}
if (existsSync(new URL("host/host.wasm", root))) {
  add("host/host.wasm");
  add("host/wasm_exec.js");
}
const port = Number(process.env.PORT || 8139);
const origin = "http://127.0.0.1:" + port;
createServer((req, res) => {
  if (req.headers.host !== "127.0.0.1:" + port) return res.writeHead(403).end();
  const path = req.url.split("?")[0];
  if (path === "/report" && req.method === "POST" && req.headers.origin === origin) {
    let body = "";
    req.on("data", data => {
      body += data;
      if (body.length > 262144) req.destroy();
    });
    req.on("end", () => {
      try {
        console.log(JSON.stringify(JSON.parse(body)));
        res.writeHead(204).end();
      } catch {
        res.writeHead(400).end();
      }
    });
    return;
  }
  const file = files.get(path === "/" ? "/index.html" : path);
  if (!file || req.method !== "GET") return res.writeHead(404).end();
  res.writeHead(200, {
    "Content-Type": file.type, "Content-Encoding": "gzip", "Content-Length": file.body.length,
    "Cross-Origin-Opener-Policy": "same-origin", "Cross-Origin-Embedder-Policy": "require-corp",
    "Cache-Control": "no-store",
  });
  res.end(file.body);
}).listen(port, "127.0.0.1", () => console.log(origin));
