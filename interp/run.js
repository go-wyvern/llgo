// Body of the per-run launcher in run_js.go. Both inputs are trusted code.
// Keep the Emscripten factory, its UMD exports and host bindings local to
// this invocation. Never replace the outer page's Go or LLGoModule.
let active = true, failure = "", status, guest, explicitExit;
const host = (request, callback) => {
    if (!active) return "guest stopped";
    const result = dispatch(request, callback);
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
    const compiled = await WebAssembly.compile(wasm);
    if (!active) return;
    guest = await create({
        noInitialRun: true,
        noExitRuntime: false,
        thisProgram: "main.go",
        print: print(1),
        printErr: print(2),
        onExit(code) { status = code; },
        llgoReportExit(low, high) { explicitExit = [low, high]; },
        instantiateWasm(imports, receive) {
            receive(new WebAssembly.Instance(compiled, imports));
        },
    });
    if (!active) return;
    const code = guest.callMain([]);
    while (active && status === undefined && guest.Asyncify?.currData) {
        await new Promise(resolve => setTimeout(resolve, 0));
    }
    return status ?? code ?? 0;
}

function stop() {
    active = false;
    const wait = guest?.llgoWasmHostWait;
    if (wait?.timer !== undefined) clearTimeout(wait.timer);
    dispatch = output = finish = null;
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
