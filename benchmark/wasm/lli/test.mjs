import { readFile } from "node:fs/promises";
import test from "node:test";
import { smoke } from "./interpreter.mjs";

test("repeat LLGo interpretation and recover from bad input", async () => {
  console.log(await smoke(name => readFile(new URL("build/" + name, import.meta.url))));
});
