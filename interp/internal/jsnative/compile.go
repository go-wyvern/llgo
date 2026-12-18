//go:build (cgo && !ios && !llgo && (darwin || linux || windows)) || (llgo && js && wasm && llgo.lli && llgo.wasmcompiler)

// Package jsnative lowers in-memory Go SSA to the same native LLGo ABI
// as a dynamic module built on the desktop.
package jsnative

import (
	"fmt"
	"go/ast"
	"go/types"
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
	p.SetPython(func() *types.Package { return nil })
	p.TypeSizes(types.SizesFor("gc", "wasm"))
	opts := cl.Options{
		HostNonRecoverMethods:    noRecover,
		SharePromotedMethods:     globals["__llgo_module_nocallers"],
		DisableInlineBodyImports: true,
		ExportRename:             true,
		ShadowStack:              !globals["__llgo_module_nocallers"],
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
	if err = jsmodule.Prepare(r, globals); err != nil {
		return nil, err
	}
	return r, nil
}
