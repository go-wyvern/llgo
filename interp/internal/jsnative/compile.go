//go:build (cgo && !ios && !llgo && (darwin || linux || windows)) || (llgo && js && wasm && llgo.lli && llgo.wasmcompiler)

// Package jsnative lowers in-memory Go SSA to the same native LLGo ABI
// as a dynamic module built on the desktop.
package jsnative

import (
	"fmt"
	"go/ast"
	"go/types"
	"slices"
	"sync"

	"github.com/xgo-dev/llgo/cl"
	"github.com/xgo-dev/llgo/internal/abi"
	"github.com/xgo-dev/llgo/internal/cabi"
	"github.com/xgo-dev/llgo/internal/jsmodule"
	"github.com/xgo-dev/llgo/internal/optlevel"
	llssa "github.com/xgo-dev/llgo/ssa"
	"golang.org/x/tools/go/ssa"
)

var initialize sync.Once

// Lower owns one LLVM context per compilation. The caller must dispose
// the returned package's program after emitting the module.
func Lower(pkg *ssa.Package, syntax []*ast.File, rt *types.Package, globals, noRecover map[string]bool) (result llssa.Package, err error) {
	return lower(pkg, syntax, rt, globals, noRecover, nil, false)
}

// LowerEditable compiles the complete package with conservative call
// boundaries for functions that may be replaced later.
func LowerEditable(pkg *ssa.Package, syntax []*ast.File, rt *types.Package, globals, noRecover, names map[string]bool) (llssa.Package, error) {
	return lower(pkg, syntax, rt, globals, noRecover, names, false)
}

// LowerFunctions lowers only the selected source symbols for an incremental update.
func LowerFunctions(pkg *ssa.Package, syntax []*ast.File, rt *types.Package, globals, noRecover, names map[string]bool) (llssa.Package, error) {
	if len(names) == 0 {
		return nil, fmt.Errorf("interp: empty function selection")
	}
	return lower(pkg, syntax, rt, globals, noRecover, names, true)
}

func lower(pkg *ssa.Package, syntax []*ast.File, rt *types.Package, globals, noRecover, names map[string]bool, update bool) (result llssa.Package, err error) {
	if rt == nil || rt.Path() != llssa.PkgRuntime || rt.Scope().Lookup("ptrtype") == nil {
		return nil, fmt.Errorf("interp: missing LLGo runtime metadata, rebuild host imports with wasmimports -native")
	}
	if pkg == nil || pkg.Pkg == nil || pkg.Pkg.Name() != "main" || pkg.Func("main") == nil {
		return nil, fmt.Errorf("interp: expected a main package with func main()")
	}
	initialize.Do(func() { llssa.Initialize(llssa.InitAll) })
	p := llssa.NewProgram(&llssa.Target{GOOS: "js", GOARCH: "wasm", WasmProfile: "j32", WasmProvider: "gojs", LLVMTarget: "wasm32-unknown-emscripten", WasmReflectBridges: true, OptLevel: optlevel.O1})
	defer func() {
		if v := recover(); v != nil {
			result = nil
			err = fmt.Errorf("interp: lower LLGo module: %v", v)
		}
		if result == nil {
			p.Dispose()
		}
	}()
	p.EnableGCRoots(true)
	p.EnableLogicalGoroutineLocality(true)
	p.EnableCooperativeSafepoints(true)
	p.SetRuntime(rt)
	p.SetWasmHostGlobals(globals)
	p.SetPython(func() *types.Package { return nil })
	p.TypeSizes(types.SizesFor("gc", "wasm"))
	opts := cl.Options{
		HostNonRecoverMethods:    noRecover,
		SharePromotedMethods:     globals["__llgo_module_nocallers"],
		DisableInlineBodyImports: true,
		ExportRename:             true,
		ShadowStack:              !globals["__llgo_module_nocallers"],
	}
	if len(names) != 0 {
		opts.EditableFunctions = selectedFunctions(pkg, names)
		if len(opts.EditableFunctions) != len(names) {
			return nil, fmt.Errorf("interp: missing requested function body")
		}
		opts.UpdateFunctions = update
	}
	r, _, err := cl.NewPackageExWithEmbedMetaOptions(p, nil, nil, nil, pkg, syntax, nil, false, opts)
	if err != nil {
		return nil, err
	}
	cfg := abi.AggregateLoweringConfig{GoWordSize: p.GoWordSize(), GCRoots: p.GCRootsEnabled(), Wasm: true}
	abi.LowerLargeAggregates(p.TargetData(), r.Module(), cfg)
	cabi.NewTransformer(p, p.Target().LLVMTarget, "", true).LowerGoABI(r.Path(), r.Module())
	if err := r.SpecializeSIMD(); err != nil {
		return nil, err
	}
	abi.LowerAggregateCopies(p.TargetData(), r.Module(), cfg)
	r.ApplyTargetBaseline()
	if update {
		err = jsmodule.PrepareFunctions(r, globals, names)
	} else {
		err = jsmodule.Prepare(r, globals)
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

// selectedFunctions looks up declared methods directly. Asking go/ssa to
// construct method sets here would synthesize thousands of unused wrappers.
func selectedFunctions(pkg *ssa.Package, names map[string]bool) []*ssa.Function {
	bodies := make([]*ssa.Function, 0, len(names))
	add := func(f *types.Func) {
		name := llssa.FuncName(pkg.Pkg, f.Name(), f.Signature().Recv(), false)
		if names[name] {
			if fn := pkg.Prog.FuncValue(f); fn != nil && len(fn.Blocks) > 0 {
				bodies = append(bodies, fn)
			}
		}
	}
	for _, member := range pkg.Members {
		switch v := member.(type) {
		case *ssa.Function:
			if obj, ok := v.Object().(*types.Func); ok {
				add(obj)
			}
		case *ssa.Type:
			if n, ok := v.Type().(*types.Named); ok && !v.Object().(*types.TypeName).IsAlias() {
				for i := 0; i < n.NumMethods(); i++ {
					add(n.Method(i))
				}
			}
		}
	}
	slices.SortFunc(bodies, func(a, b *ssa.Function) int { return int(a.Pos() - b.Pos()) })
	return bodies
}
