// This package replaces the interpreter in a staged SPX Web build.
package ispx

import (
	"errors"
	"flag"
	"sync"

	spxfs "github.com/goplus/spx/v4/fs"
	"github.com/goplus/spx/v4/internal/engine"
	"github.com/goplus/spx/v4/pkg/ispx/internal/memfs"
)

var (
	mu       sync.Mutex
	running  chan struct{}
	ready    bool
	gameMain func()
)

func stopRunAndLock() {
	mu.Lock()
	for running != nil {
		done := running
		mu.Unlock()
		engine.RequestExit(0)
		<-done
		mu.Lock()
	}
}

// RegisterCompiled installs the executable entry point before JS starts a game.
func RegisterCompiled(entry func()) {
	gameMain = entry
}

func Build(files map[string][]byte) error {
	stopRunAndLock()
	defer mu.Unlock()
	fsys := memfs.FS(files)
	spxfs.RegisterSchema("", func(path string) (spxfs.Dir, error) {
		return newResourceDir(fsys, path), nil
	})
	ready = true
	return nil
}

func Run() (int, error) {
	mu.Lock()
	if running != nil || !ready || gameMain == nil {
		mu.Unlock()
		return 1, errors.New("project not ready")
	}
	running = make(chan struct{})
	ready = false
	mu.Unlock()
	defer func() {
		mu.Lock()
		close(running)
		running = nil
		mu.Unlock()
	}()
	// SPX registers game flags on every launch. The page can reuse this
	// Wasm instance across runs, so each game needs its own flag set.
	old := flag.CommandLine
	flag.CommandLine = flag.NewFlagSet(old.Name(), flag.ContinueOnError)
	defer func() { flag.CommandLine = old }()
	gameMain()
	return 0, nil
}

func Shutdown() error {
	stopRunAndLock()
	mu.Unlock()
	return nil
}
