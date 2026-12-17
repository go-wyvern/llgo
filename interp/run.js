// Body of the per-run launcher in run_js.go. Both inputs are trusted code.
// Keep the Emscripten factory, its UMD exports and host bindings local to
// this invocation. Never replace the outer page's Go or LLGoModule.
let active = true, failure = "", status, guest, explicitExit;
// A delayed event can finish main in the middle of a batch of events.
// Asyncify completes synchronously, before the await below can resume.
const deliver = callback => (...args) => {
    const parked = guest.Asyncify?.currData;
    try {
        return callback(...args);
    } finally {
        if (active && parked && !guest.Asyncify.currData) exited();
    }
};
const host = (request, callback) => {
    if (!active) return "guest stopped";
    const result = dispatch(request, callback && deliver(callback));
    if (typeof result === "string") failure = result;
    return result;
};
// Go's syscall/fs_js.go writes through the JS filesystem. LLGo runtime
// diagnostics use the Emscripten print functions below.
const fs = Object.create(globalThis.fs || null);
fs.write = (fd, buffer, offset, length, position, cb) => {
    if (fd !== 1 && fd !== 2) {
        return globalThis.fs.write(fd, buffer, offset, length, position, cb);
    }
    if (active) output(fd, buffer.subarray(offset, offset + length));
    cb(null, length);
};
const globals = new Proxy(globalThis, {
    get(target, key) {
        if (key === "__llgoInterpHost") return host;
        if (key === "fs" && target.fs) return fs;
        return target[key];
    },
});
const print = fd => (...parts) => {
    if (active) output(fd, parts.join(" ") + "\n");
};

async function run() {
    const load = new Function("globalThis", "module", "exports", "define",
        factory + "\nreturn LLGoModule;");
    const create = load(globals);
    // Browsers limit synchronous Wasm instantiation on the main thread.
    // Emscripten's instantiateWasm hook has no rejection callback, so
    // propagate both instantiation and factory failures to this promise.
    guest = await new Promise((resolve, reject) => {
        const ready = create({
            noInitialRun: true,
            noExitRuntime: false,
            thisProgram: "main.go",
            print: print(1),
            printErr: print(2),
            onExit(code) { status = code; },
            llgoReportExit(low, high) { explicitExit = [low, high]; },
            instantiateWasm(imports, receive) {
                WebAssembly.instantiate(wasm, imports).then(({instance}) => {
                    if (active) receive(instance);
                }).catch(reject);
            },
        });
        Promise.resolve(ready).then(resolve, reject);
    });
    if (!active) return;
    const code = guest.callMain([]);
    // Park without polling while the script waits for browser events.
    if (active && status === undefined && guest.Asyncify?.currData) {
        await guest.Asyncify.whenDone();
    }
    return status ?? code ?? 0;
}

function stop() {
    active = false;
    // A nested host call may cancel the run before the guest re-parks.
    // Clear the final timer after that JS stack has unwound.
    queueMicrotask(() => {
        const wait = guest?.llgoWasmHostWait;
        if (wait?.timer !== undefined) clearTimeout(wait.timer);
    });
    dispatch = output = finish = exited = null;
}
function complete(code, error) {
    if (!active) return;
    const done = finish;
    stop();
    if (explicitExit && !failure && !error) {
        done(explicitExit[0], explicitExit[1], "");
    } else {
        done(code, 0, failure || error || (code === 2 ? "unhandled guest panic" : ""));
    }
}
run().then(code => complete(code, ""), error => {
    if (error?.name === "ExitStatus") complete(error.status, "");
    else complete(2, String(error));
});
return stop;
