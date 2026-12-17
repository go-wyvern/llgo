package build

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/xgo-dev/llgo/internal/optlevel"
	"github.com/xgo-dev/llgo/internal/wasmdebug"
	"github.com/xgo-dev/llvm"
)

// BuildJSModule emits a position-independent Wasm module for an LLGo host.
// Only the script is linked here. Its imports, including the Go runtime,
// must be supplied by the already initialized host.
func BuildJSModule(dir, name string, source, host []byte) ([]byte, error) {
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
	var globals map[string]bool
	if len(host) != 0 {
		globals, err = wasmdebug.GlobalExports(host)
		if err != nil {
			return nil, fmt.Errorf("llgo: inspect dynamic host: %w", err)
		}
		if globals[jsModuleNoCallers] {
			conf.Tags = "llgo.dylink,llgo.wasm.nocallers"
		}
		for _, name := range []string{"llvm_gc_root_chain", "__stack_pointer", "__asyncify_state", "__asyncify_data"} {
			if !globals[name] {
				return nil, fmt.Errorf("llgo: expected a host built with llgo.dylink (missing %s)", name)
			}
		}
	}
	ir := filepath.Join(temp, "script.ll")
	if err := emitJSModuleIR(Invocation{Dir: dir, Args: []string{src}, Config: conf}, ir, globals); err != nil {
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
	level := "-O1"
	if globals[jsModuleNoCallers] {
		level = "-O2"
	}
	raw := filepath.Join(temp, "raw.wasm")
	for _, cmd := range []*exec.Cmd{
		exec.Command(clang, "-target", "wasm32-unknown-emscripten", level, "-fPIC", "-fwasm-exceptions", "-mllvm", "-wasm-enable-sjlj", "-c", ir, "-o", obj),
		exec.Command(ld, "--experimental-pic", "-shared", "--no-entry", "--allow-undefined",
			"--export=main.main", "--export=main.init", "--gc-sections", obj, "-o", raw),
		// Asyncify must use the same state and stack while unwinding through
		// a call into the main module, including a yielding runtime.GC.
		exec.Command(opt, raw, "--enable-exception-handling", "--enable-mutable-globals", "--enable-bulk-memory", "--enable-nontrapping-float-to-int", "--enable-sign-ext", "--enable-reference-types", "--enable-multivalue", "--asyncify", "--pass-arg=asyncify-import-globals", "-O2", "-o", out),
	} {
		if log, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("llgo: %s: %w\n%s", cmd.Path, err, log)
		}
	}
	return os.ReadFile(out)
}

func emitJSModuleIR(inv Invocation, path string, globals map[string]bool) error {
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
	setWasmEHFeatures(mod, false)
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
	if globals != nil {
		// A type can reference the signatures of hundreds of host methods.
		// Discard the redundant graph here, before it pulls in imports from
		// packages which are private implementation details of the host.
		for g := mod.FirstGlobal(); !g.IsNil(); g = llvm.NextGlobal(g) {
			if g.IsDeclaration() || g.Name() == "llvm.used" || g.Name() == "llvm.compiler.used" {
				continue
			}
			g.SetComdat(llvm.Comdat{})
			g.SetVisibility(llvm.DefaultVisibility)
			if g.Linkage() == llvm.WeakODRLinkage && globals[g.Name()] {
				g.SetInitializer(llvm.Value{})
				g.SetLinkage(llvm.ExternalLinkage)
			} else {
				g.SetLinkage(llvm.InternalLinkage)
			}
		}
		for fn := mod.FirstFunction(); !fn.IsNil(); fn = llvm.NextFunction(fn) {
			if !fn.IsDeclaration() && fn.Name() != "main.main" && fn.Name() != "main.init" {
				fn.SetComdat(llvm.Comdat{})
				fn.SetVisibility(llvm.DefaultVisibility)
				fn.SetLinkage(llvm.InternalLinkage)
			}
		}
		opts := llvm.NewPassBuilderOptions()
		defer opts.Dispose()
		if err := mod.RunPasses("globaldce", pkg.Prog.TargetMachine(), opts); err != nil {
			return err
		}
	}
	return os.WriteFile(path, []byte(mod.String()), 0600)
}
