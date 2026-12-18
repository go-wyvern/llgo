//go:build js && wasm

package interp

import "go/types"

// Import lets browser frontends use the interpreter as a types.Importer.
// Desktop frontends retain their normal module-aware importer.
func (c *Context) Import(path string) (*types.Package, error) {
	return c.Imports.frontendImport(path)
}
