package main

import (
	"fmt"
	"go/token"
	"go/types"
	"os"
	"path/filepath"

	"github.com/xgo-dev/llgo/internal/wasmmeta"
	"golang.org/x/tools/go/packages"
)

// A compiler archive ships with generated LLVM bindings. Existing hosts
// pass -handles for both the interpreter and compiler builds.
func nativeLayout() bool {
	if *native {
		return true
	}
	archive := os.Getenv("LLGO_LLI_ARCHIVE")
	if !*handles || archive == "" || filepath.Base(archive) == "liblli.a" {
		return false
	}
	_, err := os.Stat(filepath.Join(filepath.Dir(archive), "llvm-wasm", "go.mod"))
	return err == nil
}

// LLVM lowering refers to private aliases (ptrtype, functype, ...) and
// helper signatures in LLGo's runtime. The normal Go importer omits these.
// Encode their type identities as exported metadata in the runtime entry.
func runtimePackage(cfg packages.Config, tags string) (*types.Package, error) {
	cfg.Mode = packages.LoadSyntax
	const runtimeTags = "llgo,llgo.wasm.gc.linear,llgo.dylink,llgo.lli,llgo.wasmcompiler"
	if tags != "" {
		tags += ","
	}
	cfg.BuildFlags = []string{"-tags=" + tags + runtimeTags}
	pkgs, err := packages.Load(&cfg, wasmmeta.RuntimePath)
	if err != nil {
		return nil, err
	}
	if len(pkgs) != 1 {
		return nil, fmt.Errorf("wasmimports: expected one LLGo runtime package")
	}
	p := pkgs[0]
	if len(p.Errors) > 0 {
		return nil, p.Errors[0]
	}
	if p.IllTyped || p.Types == nil || !p.Types.Complete() {
		return nil, fmt.Errorf("wasmimports: incomplete LLGo runtime types")
	}
	pkg := p.Types
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		obj := scope.Lookup(name)
		if obj.Exported() {
			continue
		}
		var key string
		var typ types.Type
		switch v := obj.(type) {
		case *types.TypeName:
			t, ok := types.Unalias(v.Type()).(*types.Named)
			if !ok || t.TypeParams().Len() != 0 {
				continue
			}
			key, typ = wasmmeta.TypePrefix+name, types.NewPointer(t)
		case *types.Func:
			if v.Type().(*types.Signature).TypeParams().Len() != 0 {
				continue
			}
			key, typ = wasmmeta.FuncPrefix+name, v.Type()
		default:
			continue
		}
		if scope.Insert(types.NewVar(token.NoPos, pkg, key, typ)) != nil {
			return nil, fmt.Errorf("wasmimports: duplicate runtime metadata %s", key)
		}
	}
	return pkg, nil
}

// LLGo replaces the Go hash trie with a larger structure. It is embedded
// by value in sync.Map, so exporting the stock Go layout would place
// every field following an embedded sync.Map at the wrong offset.
func nativeOverlay(cfg *packages.Config) error {
	locate := *cfg
	locate.Mode = packages.LoadFiles
	const patch = "github.com/xgo-dev/llgo/runtime/_patch/internal/sync"
	pkgs, err := packages.Load(&locate, "internal/sync", patch)
	if err != nil {
		return err
	}
	paths := make(map[string]string)
	for _, p := range pkgs {
		for _, file := range p.GoFiles {
			if filepath.Base(file) == "hashtriemap.go" {
				paths[p.PkgPath] = file
			}
		}
	}
	if paths["internal/sync"] == "" || paths[patch] == "" {
		return fmt.Errorf("wasmimports: cannot locate LLGo hashtriemap patch")
	}
	data, err := os.ReadFile(paths[patch])
	if err != nil {
		return err
	}
	cfg.Overlay = map[string][]byte{paths["internal/sync"]: data}
	return nil
}
