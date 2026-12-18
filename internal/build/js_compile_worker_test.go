/*
 * Copyright (c) 2026 The XGo Authors (xgo.dev). All rights reserved.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package build

import (
	"bytes"
	"os/exec"
	"testing"
)

func TestJSCompileWorker(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required")
	}
	const script = `
const assert = require('node:assert/strict');
const vm = require('node:vm');
const source = require('node:fs').readFileSync(0, 'utf8');
const location = {href: 'https://example.org/app/index.html'};
const options = {loader:'tools/loader.js', wasm:'tools/host.wasm', entry:'build',
                 args:[{source:Uint8Array.of(42)}]};
const globals = 'host.first\0host.second', noRecover = 'pkg.T.Method';
const image = Uint8Array.of(0,97,115,109,1,0,0,0), memoryBytes = 65536;
const workers = [];
class Worker {
  constructor(url, opts) {
    assert.equal(url.href, 'https://example.org/app/tools/loader.js');
    assert.equal(opts.name, 'llgo.compile');
    this.stops = 0;
    workers.push(this);
  }
  postMessage(msg) { this.msg = structuredClone(msg); }
  terminate() { this.stops++; }
}
const host = Object.assign(function(){}, {globals, noRecover});
const page = {Go:class {}, WebAssembly, Worker, URL, location, setTimeout, clearTimeout, DOMException,
              Uint8Array, __llgoDynamic:host};
vm.runInNewContext(source, page);
const compile = extra => page.Go.compileInWorker({...options, ...extra});
function realm(name, publish) {
  const worker = {name, Uint8Array, Error, setTimeout, performance:{timeOrigin:1000, now:() => 23.5}, fetch:async () => ({ok:true}),
    WebAssembly:{instantiateStreaming:async () => ({
      instance:{exports:{memory:{buffer:new ArrayBuffer(memoryBytes)}}}
    })},
    postMessage(result, transfer) { this.reply = structuredClone(result, {transfer}); },
    Go:class {
      run() {
        const linker = worker.__llgoDynamic = {globals:'compiler', noRecover:'compiler'};
        worker.build = arg => {
          assert.equal(linker.globals, globals);
          assert.equal(linker.noRecover, noRecover);
          assert.deepEqual(arg, options.args[0]);
          return publish(() => linker.publishModule(image.slice()), linker.compileProgress, linker.compileStats, linker.optLevel);
        };
        return new Promise(() => {});
      }
    }
  };
  vm.runInNewContext('class DedicatedWorkerGlobalScope {}\n' +
    'Object.setPrototypeOf(globalThis, DedicatedWorkerGlobalScope.prototype);\n' + source, worker);
  return worker;
}
const watchdog = setTimeout(() => { throw Error('unsettled compile'); }, 5000);
(async () => {
  assert.equal(page.onmessage, undefined);
  assert.equal(realm('other').onmessage, undefined);
  delete page.__llgoDynamic;
  await assert.rejects(compile(), /dynamic host/);
  page.__llgoDynamic = host;
  const cancel = new AbortController();
  cancel.abort();
  await assert.rejects(compile({signal:cancel.signal}));
  assert.equal(workers.length, 0);

  const pending = compile();
  const first = workers[0];
  assert.deepEqual(first.msg, {wasm:'https://example.org/app/tools/host.wasm',
                    entry:options.entry, args:options.args, globals, noRecover});
  const type = 'llgo.compile';
  first.onmessage({data:{progress:1}});
  first.onmessage({data:{type,image,memoryBytes}});
  assert.deepEqual(structuredClone(await pending), {image,memoryBytes});
  assert.equal(first.stops, 1);

  delete host.noRecover;
  async function failed(send, reason) {
    const pending = compile();
    const w = workers.at(-1);
    assert.equal(w.msg.noRecover, undefined);
    send(w);
    await assert.rejects(pending, reason);
  }
  await failed(w => w.onmessage({data:{type,error:'type check failed', image}}), /type check failed/);
  await failed(w => w.onmessage({data:{type}}), /missing/);
  await failed(w => {
    page.__llgoDynamic = {...host};
    w.onmessage({data:{type,image,memoryBytes}});
  }, /host changed/);
  await failed(w => w.onerror({message:'load failed'}), /load failed/);
  await failed(w => w.onmessageerror(), /unreadable/);
  const aborted = new AbortController();
  const stop = compile({signal:aborted.signal});
  aborted.abort();
  await assert.rejects(stop);
  await assert.rejects(compile({timeoutMs:1}), /timed out/);
  await assert.rejects(compile({args:[()=>{}]}));
  assert.equal(workers.length, 9);
  for (const w of workers) assert.equal(w.stops, 1);

  // An observer stays on the page. Only the subscription flag crosses the
  // worker boundary, and progress must never settle the module promise.
  await assert.rejects(compile({onProgress:true}), /onProgress/);
  page.__llgoDynamic = Object.assign(host, {noRecover});
  const seen = [];
  const observed = compile({onProgress:(stage, at) => seen.push([stage, at])});
  const client = workers.at(-1);
  assert.equal(client.msg.progress, true);
  const server = realm('llgo.compile', (emit, mark) => {
    for (const stage of ['go', 'ssa', 'ir']) mark(stage);
    emit();
  });
  server.postMessage = (data, transfer) => client.onmessage({data:structuredClone(data, {transfer})});
  await server.onmessage({data:client.msg});
  assert.deepEqual(structuredClone(await observed), {image,memoryBytes});
  assert.deepEqual(seen, ['ready','go','ssa','ir'].map(stage => [stage,1023.5]));
  assert.equal(client.stops, 1);

  for (const optLevel of [-1, 3, 0.5, "1", null])
    await assert.rejects(compile({optLevel}), /optLevel/);
  await assert.rejects(compile({incremental:"file"}), /incremental/);
  host.noSuspend = 'pkg.leaf';
  const profiled = compile({profile:true, optLevel:0});
  delete host.noSuspend;
  const monitor = workers.at(-1);
  const instrumented = realm('llgo.compile', (emit, mark, stats, level) => {
    assert.equal(level, 0);
    assert.equal(instrumented.__llgoDynamic.noSuspend, 'pkg.leaf');
    mark('go');
    stats.functions = 9;
    emit();
  });
  await instrumented.onmessage({data:monitor.msg});
  monitor.onmessage({data:instrumented.reply});
  assert.deepEqual(structuredClone(await profiled), {image,memoryBytes,stats:{goMs:0,functions:9}});

  // Each request gets a separate worker. The private previous image
  // survives transfer of the caller's result, but not a compiler change.
  async function edit(version, expected, opts={}) {
    const pending = compile({incremental:true,...opts});
    const worker = workers.at(-1);
    const server = realm('llgo.compile', emit => {
      const slot = server.__llgoDynamic.editState;
      assert.equal(!!slot.functionMode, opts.incremental === 'function');
      assert.equal(!!slot.image, expected);
      if (expected) {
        assert.equal(slot.previous, 'template');
        assert.deepEqual(slot.image, image);
      }
      slot.key = 'template';
      slot.reused = expected;
      emit();
    });
    if (opts.wasm instanceof WebAssembly.Module) {
      server.fetch = async () => assert.fail("refetched precompiled module");
      server.WebAssembly.instantiate = async mod => {
        assert.ok(mod instanceof WebAssembly.Module);
        return (await server.WebAssembly.instantiateStreaming()).instance;
      };
    } else {
      server.crypto = require('node:crypto').webcrypto;
      server.fetch = async () => ({ok:true,clone:()=>({arrayBuffer:async()=>Uint8Array.of(version).buffer})});
    }
    await server.onmessage({data:worker.msg});
    worker.onmessage({data:server.reply});
    const result = await pending;
    assert.equal(result.reusedCode, expected);
    result.image.fill(99);
  }
  await edit(1,false);
  await edit(1,true);
  await edit(2,false);
  await edit(2,false,{wasm:'tools/new.wasm'});
  page.__llgoDynamic = Object.assign(function(){}, {globals,noRecover});
  await edit(2,false,{wasm:'tools/new.wasm'});

  await edit(2,false,{wasm:'tools/new.wasm', optLevel:1});
  const wasm = new WebAssembly.Module(image);
  await edit(1,false,{wasm});
  await edit(1,true,{wasm});
  page.__llgoDynamic.noSuspend = "pkg.newLeaf";
  await edit(1,false,{wasm});
  await edit(1,true,{wasm});
  await edit(1,false,{wasm:new WebAssembly.Module(image)});
  // A numeric template and an independently callable function image
  // produced by the same compiler are not interchangeable.
  await edit(1,false,{wasm,incremental:'function'});
  await edit(1,true,{wasm,incremental:'function'});
  await edit(1,false,{wasm});
  await edit(1,false,{incremental:'function'});
  await edit(1,true,{incremental:'function'});
  await edit(2,false,{incremental:'function'});
  const broken = compile({onProgress() { throw Error('observer failed'); }});
  const bad = workers.at(-1);
  bad.onmessage({data:{type:type+'.progress',stage:'ready',at:10}});
  await assert.rejects(broken, /observer failed/);
  assert.equal(bad.stops, 1);

  async function build(publish) {
    const worker = realm('llgo.compile', publish);
    await worker.onmessage({data:first.msg});
    assert.equal(worker.onmessage, null);
    return worker.reply;
  }
  assert.deepEqual(await build((emit, mark) => { assert.equal(mark, undefined); emit(); }), {type,image,memoryBytes});
  assert.deepEqual(await build(emit => { emit(); return new Error('late failure'); }),
                   {type,error:'late failure'});
  for (const publish of [() => {}, emit => { emit(); emit(); }]) {
    const result = await build(publish);
    assert.match(result.error, /expected one compiled module/);
    assert.equal(result.image, undefined);
  }
})().then(() => clearTimeout(watchdog), err => { console.error(err); process.exit(1); });
`
	cmd := exec.Command(node, "-e", script)
	cmd.Stdin = bytes.NewReader(jsCompileWorker)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile worker: %v\n%s", err, out)
	}
}
