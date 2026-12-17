package build

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/xgo-dev/llgo/internal/optlevel"
	"github.com/xgo-dev/llvm"
)

// BuildJSModule emits a position-independent Wasm module for an LLGo host.
// Only the script is linked here. Its imports, including the Go runtime,
// must be supplied by the already initialized host.
func BuildJSModule(dir, name string, source []byte) ([]byte, error) {
	if filepath.Base(name) != name || filepath.Ext(name) != ".go" {
		return nil, errors.New("llgo: expected a Go filename")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	temp, err := os.MkdirTemp("", "llgo-js-module-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	src := filepath.Join(temp, name)
	if err := os.WriteFile(src, source, 0600); err != nil {
		return nil, err
	}
	conf := NewDefaultConf(ModeGen)
	conf.Goos, conf.Goarch = "js", "wasm"
	conf.OptLevel = optlevel.O1
	conf.PCLNMode, conf.PCLNModeSet = PCLNNone, true
	conf.scriptWorkFile, err = jitWorkspace(dir, temp, nil)
	if err != nil {
		return nil, fmt.Errorf("llgo: prepare script workspace: %w", err)
	}
	conf.LoaderBuildFlags = []string{"-mod=readonly"}
	ir := filepath.Join(temp, "script.ll")
	if err := emitJSModuleIR(Invocation{Dir: dir, Args: []string{src}, Config: conf}, ir); err != nil {
		return nil, err
	}
	obj, out := filepath.Join(temp, "script.o"), filepath.Join(temp, "script.wasm")
	clang := siblingTool(os.Getenv("LLVM_CONFIG"), "clang")
	if clang == "" {
		clang, err = exec.LookPath("clang")
		if err != nil {
			return nil, err
		}
	}
	ld := siblingTool(clang, "wasm-ld")
	if ld == "" {
		ld, err = exec.LookPath("wasm-ld")
		if err != nil {
			return nil, err
		}
	}
	opt, err := resolveWasmOpt()
	if err != nil {
		return nil, err
	}
	raw := filepath.Join(temp, "raw.wasm")
	for _, cmd := range []*exec.Cmd{
		exec.Command(clang, "-target", "wasm32-unknown-emscripten", "-O1", "-fPIC", "-c", ir, "-o", obj),
		exec.Command(ld, "--experimental-pic", "-shared", "--no-entry", "--allow-undefined",
			"--export=main.main", "--export=main.init", "-Bsymbolic", "--gc-sections", obj, "-o", raw),
		// Asyncify must use the same state and stack while unwinding through
		// a call into the main module, including a yielding runtime.GC.
		exec.Command(opt, raw, "--enable-mutable-globals", "--enable-bulk-memory", "--enable-nontrapping-float-to-int", "--enable-sign-ext", "--enable-reference-types", "--enable-multivalue", "--asyncify", "--pass-arg=asyncify-import-globals", "-o", out),
	} {
		if log, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("llgo: %s: %w\n%s", cmd.Path, err, log)
		}
	}
	return os.ReadFile(out)
}

func emitJSModuleIR(inv Invocation, path string) error {
	scriptCompiler.Lock()
	defer scriptCompiler.Unlock()
	pkgs, err := Build(inv)
	if err != nil {
		return err
	}
	pkg := pkgs[0].LPkg
	defer pkg.Prog.Dispose()
	mod := pkg.Module()
	mod.SetTarget(pkg.Prog.Target().Spec().Triple)
	mod.SetDataLayout(pkg.Prog.DataLayout())
	for _, name := range []string{"main.init", "main.main"} {
		if fn := mod.NamedFunction(name); fn.IsNil() || fn.BasicBlocksCount() == 0 {
			return fmt.Errorf("llgo: script is missing %s", name)
		}
	}
	// Normally the static linker coalesces these linkonce definitions.
	// Import both from the host so GC sees frames in either module.
	for _, name := range []string{"llvm_gc_root_chain", "llvm_gc_root_sjlj_replaying"} {
		if g := mod.NamedGlobal(name); !g.IsNil() {
			g.SetInitializer(llvm.Value{})
			g.SetLinkage(llvm.ExternalLinkage)
		}
	}
	return os.WriteFile(path, []byte(mod.String()), 0600)
}
