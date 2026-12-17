package build

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/xgo-dev/llgo/internal/optlevel"
)

// BuildJSImage compiles a main file for the browser. The returned LLGoModule
// factory belongs to this Wasm binary and does not include the Go JS loader.
func BuildJSImage(dir, name string, source []byte, packages map[string]map[string][]byte) (wasm, factory []byte, err error) {
	if filepath.Base(name) != name || filepath.Ext(name) != ".go" {
		return nil, nil, errors.New("llgo: expected a Go filename")
	}
	temp, err := os.MkdirTemp("", "llgo-js-src-*")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(temp)
	conf := NewDefaultConf(ModeBuild)
	conf.Goos, conf.Goarch = "js", "wasm"
	conf.Tags = "llgo.interp"
	conf.OptLevel = optlevel.O1
	conf.PCLNMode, conf.PCLNModeSet = PCLNNone, true
	conf.OutFile = filepath.Join(temp, "main.wasm")
	conf.captureGoJSFactory = func(path string) error {
		factory, err = os.ReadFile(path)
		return err
	}
	if err := buildScript(conf, dir, temp, name, source, packages); err != nil {
		return nil, nil, err
	}
	if len(factory) == 0 {
		return nil, nil, errors.New("llgo: missing GoJS factory")
	}
	wasm, err = os.ReadFile(conf.OutFile)
	if err != nil {
		return nil, nil, err
	}
	return wasm, factory, nil
}
