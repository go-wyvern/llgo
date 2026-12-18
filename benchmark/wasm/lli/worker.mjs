import { smoke } from "./interpreter.mjs";

async function read(name) {
  const response = await fetch("build/" + name);
  if (!response.ok) throw Error(name + " returned " + response.status);
  return new Uint8Array(await response.arrayBuffer());
}
try {
  const report = { status: "passed", smoke: await smoke(read) };
  if (new URL(location.href).searchParams.has("compare")) {
    const { compare } = await import("./compare.mjs");
    report.comparisonMs = await compare(read);
  }
  postMessage(report);
} catch (error) {
  postMessage({ status: "failed", error: String(error) });
}
