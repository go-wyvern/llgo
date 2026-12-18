import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import test from "node:test";
import { compile, driver, verify, workload } from "./compiler.mjs";
import { reactor } from "./reactor.mjs";

const text = readFileSync(new URL("testdata/mix.ll", import.meta.url), "utf8");
const lib = new URL("build/compiler.wasm", import.meta.url);

async function tool(name) {
  const url = new URL("node_modules/browsercc/dist/" + name, import.meta.url);
  const factory = (await import(url + ".js")).default;
  const module = await WebAssembly.compile(readFileSync(new URL(url + ".wasm")));
  return driver(factory, module, name);
}

test("the small case uses unmodified LLGo IR", () => {
  assert.equal(new TextDecoder().decode(workload(text, 1)), text);
  assert.throws(() => workload(text, 0));
  assert.throws(() => workload("no kernel", 1));
  assert.throws(() => verify(Uint8Array.of(0,97,115,109,1,0,0,0), 1), /dylink/);
});

async function check(codegen) {
  const tools = { codegen, lld: await tool("lld") };
  for (const count of [1, 7, 1]) {
    const { bytes, ...stats } = await compile(tools, workload(text, count));
    assert.equal(verify(bytes, count), "1564431467");
    assert.equal(bytes.length, stats.link.bytes);
    for (const part of [stats.codegen, stats.link]) {
      assert.ok(part.initial > 0 && part.capacity >= part.initial);
      assert.ok(part.ms >= part.mainMs && part.mainMs >= 0);
    }
  }
}

test("repeat Clang and LLD invocations with cached modules", async () => {
  await check(await tool("clang"));
});

test("libLLVM recovers after invalid IR and reuses the same instance",
  { skip: !existsSync(lib) }, async () => {
    const codegen = reactor(await WebAssembly.compile(readFileSync(lib)));
    const input = workload(text, 1);
    const before = codegen(input);
    for (const invalid of ["invalid", "define i32 @f(i1 %a) { br i1 %a, label %b, label %c\nb: %v = add i32 1, 2\n br label %c\nc: ret i32 %v }"]) {
      assert.throws(() => codegen(new TextEncoder().encode(invalid)), /input.ll|dominate/);
    }
    const after = codegen(input);
    assert.deepEqual(after.data, before.data);
    assert.equal(after.stats.initial, before.stats.capacity);
    await check(codegen);
  });
