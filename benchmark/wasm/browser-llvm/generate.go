//go:build ignore

// Emit post-ABI LLGo IR for the single-worker JS host without trace metadata.
package main

import (
	"fmt"

	"github.com/xgo-dev/llgo/internal/build"
	"github.com/xgo-dev/llgo/internal/llgen"
)

func main() {
	conf := build.NewDefaultConf(build.ModeGen)
	conf.Goos, conf.Goarch = "js", "wasm"
	conf.PCLNMode, conf.PCLNModeSet = build.PCLNNone, true
	conf.Tags = "llgo.dylink,llgo.wasm.nocallers"
	fmt.Print(llgen.GeneratePostABIWithConf("./testdata/mix", conf).Text)
}
