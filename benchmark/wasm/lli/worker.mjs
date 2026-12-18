import { smoke } from "./interpreter.mjs";

async function read(name) {
  const response = await fetch("build/" + name);
  if (!response.ok) throw Error(name + " returned " + response.status);
  return new Uint8Array(await response.arrayBuffer());
}
try {
  postMessage({ status: "passed", smoke: await smoke(read) });
} catch (error) {
  postMessage({ status: "failed", error: String(error) });
}
