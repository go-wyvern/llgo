//go:build llgo && js && wasm && llgo.lli && llgo.wasmcompiler

package interp

import (
	"crypto/sha256"
	"encoding/hex"
	"syscall/js"

	"github.com/xgo-dev/llgo/interp/internal/jsimage"
)

var workerArchive editArchive

func init() {
	// ReadImports can run during initialization, before the entry callback.
	if js.Global().Get("__llgoIncremental").Truthy() {
		observeImports = workerArchive.remember
	}
}

// This runs after checking the actual program, even on cache hits. The
// compiler identity and host/linker options were checked by the worker.
func (c *Context) prepareEdit(state js.Value, pkg *Package, checked *CheckedPackage) (*CheckedPackage, *editPlan, []byte) {
	if state.Type() != js.TypeObject {
		return checked, nil, nil
	}
	archive := workerArchive.key(c.Imports)
	if archive == "" {
		return checked, nil, nil
	}
	plan := planEdits(pkg.source, checked)
	if plan == nil {
		return checked, nil, nil
	}
	hash := sha256.Sum256(plan.template)
	key := archive + ":" + hex.EncodeToString(hash[:]) + ":" + pkg.filename
	if prev := state.Get("previous"); prev.Type() == js.TypeString && prev.String() == key {
		old := state.Get("image")
		if old.Type() == js.TypeObject {
			image := make([]byte, old.Length())
			if js.CopyBytesToGo(image, old) == len(image) && jsimage.EditData(image, editSymbols, plan.values) {
				state.Set("key", key)
				state.Set("reused", true)
				return checked, nil, image
			}
		}
	}
	template, err := c.CheckPackage("main", map[string][]byte{pkg.filename: plan.template})
	if err != nil {
		return checked, nil, nil
	}
	state.Set("key", key)
	return template, plan, nil
}
