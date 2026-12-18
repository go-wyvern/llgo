import { readFile } from "node:fs/promises";
import test from "node:test";
import { compare } from "./compare.mjs";

test("ixgo, LLVM interpreter and compiled Wasm agree on every seed", async () => {
  console.log(await compare(name => readFile(new URL("build/" + name, import.meta.url))));
});
