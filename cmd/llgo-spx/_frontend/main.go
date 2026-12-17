// Run this file from the SPX v4 module. It supplies matching versions of
// ispx, ixgo and the XGo parser without adding any of them to LLGo's go.mod.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/xgobuild"
	"github.com/goplus/spx/v4/pkg/ispx"
)

// Match ispx.BuildFS up to the point where it hands Go source to ixgo.
func generate(dir string) ([]byte, error) {
	ctx := ispx.NewContext(ixgo.SupportMultipleInterp | ixgo.EnableCachedReg | xgobuild.StaticLoad)
	if err := ispx.Init(ctx); err != nil {
		return nil, err
	}
	return xgobuild.BuildFSDir(ctx, project{os.DirFS(dir)}, ".")
}

type project struct{ fs.FS }

func (p project) ReadDir(name string) ([]fs.DirEntry, error) { return fs.ReadDir(p.FS, name) }
func (p project) ReadFile(name string) ([]byte, error)       { return fs.ReadFile(p.FS, name) }
func (project) Join(elem ...string) string                   { return path.Join(elem...) }
func (project) Base(name string) string                      { return path.Base(name) }
func (project) Abs(string) (string, error)                   { return "", errors.ErrUnsupported }

func main() {
	src, err := generate(os.Args[1])
	if err == nil {
		_, err = os.Stdout.Write(src)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
