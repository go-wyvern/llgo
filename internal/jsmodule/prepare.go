// Package jsmodule prepares LLGo IR for a dynamic WebAssembly host.
package jsmodule

import (
	"fmt"
	"slices"
	"strings"

	llssa "github.com/xgo-dev/llgo/ssa"
	"github.com/xgo-dev/llvm"
)

// Prepare applies the shared module ABI before optimization, whether the
// frontend runs on the desktop or in the browser. The caller must run
// global DCE after replacing definitions with imports from the host.
func Prepare(pkg llssa.Package, globals map[string]bool) error {
	return PrepareFunctions(pkg, globals, map[string]bool{"main.init": true, "main.main": true})
}

// PrepareFunctions roots a partial update at the requested LLVM symbols,
// retaining the same external host ABI as Prepare.
func PrepareFunctions(pkg llssa.Package, globals, names map[string]bool) error {
	mod := pkg.Module()
	mod.SetTarget(pkg.Prog.Target().Spec().Triple)
	mod.SetDataLayout(pkg.Prog.DataLayout())
	SetEHFeatures(mod, false)
	for name := range names {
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
			// Imported generic methods have signatures but no bodies when
			// only export data is available. A linkonce declaration is invalid
			// LLVM IR. Leave the host responsible for any surviving references.
			if fn.IsDeclaration() {
				if fn.Linkage() != llvm.ExternalLinkage && fn.Linkage() != llvm.ExternalWeakLinkage {
					fn.SetComdat(llvm.Comdat{})
					fn.SetLinkage(llvm.ExternalLinkage)
				}
			} else if !names[fn.Name()] {
				fn.SetComdat(llvm.Comdat{})
				fn.SetVisibility(llvm.DefaultVisibility)
				fn.SetLinkage(llvm.InternalLinkage)
			}
		}
	}
	return nil
}

// SetEHFeatures preserves other target attributes while enabling Wasm EH.
func SetEHFeatures(mod llvm.Module, threads bool) {
	required := []string{"exception-handling"}
	if threads {
		// Function attributes override the backend's command-line features.
		// Preserve the capabilities selected by emcc -pthread: shared-memory
		// objects require both, and TLS accesses require atomics lowering.
		required = append(required, "atomics", "bulk-memory")
	}
	for fn := mod.FirstFunction(); !fn.IsNil(); fn = llvm.NextFunction(fn) {
		if fn.IsDeclaration() {
			continue
		}
		features := make([]string, 0, len(required))
		for _, feature := range required {
			features = append(features, "+"+feature)
		}
		for _, attr := range fn.GetFunctionAttributes() {
			if attr.IsString() && attr.GetStringKind() == "target-features" {
				for _, feature := range strings.Split(attr.GetStringValue(), ",") {
					if feature != "" && !slices.Contains(required, strings.TrimLeft(feature, "+-")) {
						features = append(features, feature)
					}
				}
			}
		}
		fn.AddFunctionAttr(mod.Context().CreateStringAttribute("target-features", strings.Join(features, ",")))
	}
}
