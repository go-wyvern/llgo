
// The compiler's bundled wasm_exec.js is also its dedicated worker script.
// The running host supplies the linker's facts, never its memory or table.
(() => {
    "use strict";
    const name = "llgo.compile";
    // Keep at most one successful template per live host. Never share its
    // buffers with a caller, who may transfer or mutate the result.
    const edits = new WeakMap();
    const compilerIDs = new WeakMap();
    let nextID = 0;

    globalThis.Go.compileInWorker = async function({loader, wasm, entry, args = [], signal, onProgress, profile = false, incremental = false, optLevel, timeoutMs = 120000}) {
        signal?.throwIfAborted();
        const host = globalThis.__llgoDynamic;
        if (typeof host?.globals !== "string") throw new Error("LLGo: no active dynamic host");
        if (!loader || !wasm || typeof entry !== "string" || !entry || !Array.isArray(args)) {
            throw new TypeError("LLGo: expected compiler loader, wasm, entry and argument array");
        }
        if (!(timeoutMs > 0 && timeoutMs <= 0x7fffffff)) throw new RangeError("LLGo: invalid compiler timeout");
        if (onProgress !== undefined && typeof onProgress !== "function") {
            throw new TypeError("LLGo: onProgress must be a function");
        }
        if (optLevel !== undefined && ![0, 1, 2].includes(optLevel)) {
            throw new TypeError("LLGo: optLevel must be 0, 1 or 2");
        }
        // A caller can compile the compiler once per editor session. Cloning a
        // WebAssembly.Module into each worker shares no instance or memory.
        if (incremental !== false && incremental !== true && incremental !== "function") {
            throw new TypeError("LLGo: incremental must be a boolean or 'function'");
        }
        const compiled = wasm instanceof WebAssembly.Module;
        const request = {wasm: compiled ? wasm : new URL(wasm, location.href).href, entry, args,
            globals: host.globals, noRecover: host.noRecover};
        // Only the opt-in flag crosses the structured clone boundary.
        if (onProgress) request.progress = true;
        if (host.noSuspend) request.noSuspend = host.noSuspend;
        if (profile) request.profile = true;
        if (optLevel !== undefined) request.optLevel = optLevel;
        const workerURL = new URL(loader, location.href);
        let scope;
        if (incremental) {
            if (compiled && !compilerIDs.has(wasm)) compilerIDs.set(wasm, ++nextID);
            scope = JSON.stringify([workerURL.href, compiled ? compilerIDs.get(wasm) : request.wasm, entry, host.globals,
                host.noRecover, request.noSuspend, request.optLevel, profile, incremental]);
            const last = edits.get(host);
            request.edit = last?.scope === scope ? {...last.edit} : {};
            if (incremental === "function") request.edit.functionMode = true;
        }
        const worker = new Worker(workerURL, {name});
        let timer, abort;
        try {
            return await new Promise((resolve, reject) => {
                abort = () => reject(signal.reason);
                signal?.addEventListener("abort", abort, {once: true});
                timer = setTimeout(() => reject(new Error("LLGo: compiler timed out")), timeoutMs);
                worker.onerror = e => reject(new Error(e.message || "LLGo: compiler worker failed"));
                worker.onmessageerror = () => reject(new Error("LLGo: unreadable compiler response"));
                worker.onmessage = ({data}) => {
                    // Ignore unrelated messages from the compiler application.
                    if (data?.type === name + ".progress") {
                        if (onProgress && !signal?.aborted && typeof data.stage === "string" && Number.isFinite(data.at)) {
                            try { onProgress(data.stage, data.at); }
                            catch (err) { reject(err); }
                        }
                        return;
                    }
                    if (data?.type !== name) return;
                    if (typeof data.error === "string") reject(new Error(data.error));
                    else if (globalThis.__llgoDynamic !== host) reject(new Error("LLGo: dynamic host changed during compilation"));
                    else if (data.image instanceof Uint8Array && data.image.length) {
                        const result = {image: data.image, memoryBytes: data.memoryBytes};
                        if (profile && data.stats) result.stats = data.stats;
                        if (incremental) {
                            result.reusedCode = data.edit?.reused === true;
                            if (data.edit?.key && !signal?.aborted) {
                                edits.set(host, {scope, edit: {compiler: data.edit.compiler,
                                    previous: data.edit.key, image: data.image.slice()}});
                            } else {
                                edits.delete(host);
                            }
                        }
                        resolve(result);
                    } else reject(new Error("LLGo: missing compiler output"));
                };
                // Clone the inputs so a cancelled build cannot detach editor buffers.
                worker.postMessage(request);
            });
        } finally {
            worker.terminate();
            clearTimeout(timer);
            signal?.removeEventListener("abort", abort);
        }
    };

    if (typeof DedicatedWorkerGlobalScope === "undefined" ||
        !(globalThis instanceof DedicatedWorkerGlobalScope) || globalThis.name !== name) return;

    async function compile({wasm, entry, args, globals, noRecover, noSuspend, progress, profile, edit, optLevel}) {
        if (entry in globalThis) throw new Error("LLGo: compiler entry already exists: " + entry);
        const go = new Go();
        let instance, digest;
        if (typeof wasm === "string") {
            const response = await fetch(wasm);
            if (!response.ok) throw new Error("LLGo: compiler HTTP " + response.status);
            // URLs can serve different compiler bytes between two edits.
            if (edit && globalThis.crypto?.subtle) {
                digest = response.clone().arrayBuffer()
                    .then(b => globalThis.crypto.subtle.digest("SHA-256", b))
                    .then(hash => new Uint8Array(hash).join(".")).catch(() => null);
            }
            ({instance} = await WebAssembly.instantiateStreaming(response, go.importObject));
        } else {
            // The page compared module identity before forwarding the edit.
            instance = await WebAssembly.instantiate(wasm, go.importObject);
            if (edit) digest = "module";
        }
        if (digest) globalThis.__llgoIncremental = true;
        const exited = go.run(instance).then(code => {
            throw new Error("LLGo: compiler exited with code " + code);
        });
        async function build() {
            // Go.run stays pending while a Go main serves JS callbacks.
            while (typeof globalThis[entry] !== "function") {
                await new Promise(resolve => setTimeout(resolve, 1));
            }
            const linker = globalThis.__llgoDynamic;
            if (!linker) throw new Error("LLGo: compiler needs llgo.dylink");
            let image, count = 0;
            const compiler = await digest;
            if (compiler) {
                linker.editState = edit.compiler === compiler ? edit : {};
                if (edit.functionMode) linker.editState.functionMode = true;
            }
            linker.globals = globals;
            linker.noRecover = noRecover;
            linker.noSuspend = noSuspend;
            linker.publishModule = bytes => { image = bytes; count++; };
            linker.optLevel = optLevel;
            let last;
            if (profile) linker.compileStats = {};
            if (progress || profile) {
                // Workers and windows have different performance time origins.
                linker.compileProgress = stage => {
                    const now = performance.now();
                    if (profile && last !== undefined) linker.compileStats[stage + "Ms"] = now - last;
                    last = now;
                    if (progress) globalThis.postMessage({
                        type: name + ".progress", stage, at: performance.timeOrigin + now
                    });
                };
                linker.compileProgress("ready");
            }
            const result = await globalThis[entry](...args);
            if (result instanceof Error) throw result;
            if (count !== 1) throw new Error("LLGo: expected one compiled module, got " + count);
            const output = {image, memoryBytes: instance.exports.memory.buffer.byteLength};
            if (profile) output.stats = linker.compileStats;
            if (linker.editState?.key) {
                output.edit = {compiler, key: linker.editState.key, reused: linker.editState.reused};
            }
            return output;
        }
        return Promise.race([exited, build()]);
    }

    globalThis.onmessage = async ({data}) => {
        globalThis.onmessage = null;
        try {
            const result = await compile(data);
            globalThis.postMessage({type: name, ...result}, [result.image.buffer]);
        } catch (err) {
            globalThis.postMessage({type: name, error: String(err?.message || err)});
        }
    };
})();
