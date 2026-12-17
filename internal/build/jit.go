package build

import (
	stdcontext "context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/xgo-dev/llgo/internal/jit"
	"github.com/xgo-dev/llgo/internal/packages"
	llssa "github.com/xgo-dev/llgo/ssa"
	gllvm "github.com/xgo-dev/llvm"
)

type jitRun struct {
	image          io.Writer
	kind           jit.ImageKind
	ctx            stdcontext.Context
	runner         string
	stdout, stderr io.Writer
}

func (r *jitRun) isLibrary() bool {
	return r != nil && r.kind == jit.Library
}

// RunJIT builds and executes a single trusted main package in a separate
// native runner. Args are package patterns or Go source files. The context
// controls the runner process. The compiler uses a fixed host configuration.
func RunJIT(ctx stdcontext.Context, runner, dir string, args []string, stdout, stderr io.Writer) ([]Package, error) {
	conf, err := newJITConfig(ctx, runner, stdout, stderr)
	if err != nil {
		return nil, err
	}
	return Build(Invocation{Dir: dir, Args: args, Config: conf})
}

// JITImageOptions selects the startup contract and optional runtime hooks.
type JITImageOptions struct {
	Kind       jit.ImageKind
	ReportExit bool
	// Packages maps an import path to Go file basenames and their contents.
	Packages map[string]map[string][]byte
}

// BuildJITImage compiles an in-memory Go main file in its module context.
// Use a private source file outside the importing module to avoid shadowing it.
func BuildJITImage(dir, name string, source []byte, output io.Writer, opts JITImageOptions) error {
	if output == nil || filepath.Base(name) != name || filepath.Ext(name) != ".go" {
		return errors.New("llgo: expected a Go filename and image writer")
	}
	conf, err := jitConfig()
	if err != nil {
		return err
	}
	srcDir, err := os.MkdirTemp("", "llgo-jit-src-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(srcDir)
	if opts.ReportExit && opts.Kind == jit.Executable {
		conf.Tags = "llgo.jit"
	}
	conf.jit = &jitRun{image: output, kind: opts.Kind}
	return buildScript(conf, dir, srcDir, name, source, opts.Packages)
}

// Native and GoJS image builds share process-wide target and cache state.
var scriptCompiler sync.Mutex

func buildScript(conf *Config, dir, srcDir, name string, source []byte, packages map[string]map[string][]byte) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	backing := filepath.Join(srcDir, name)
	if err := os.WriteFile(backing, source, 0600); err != nil {
		return err
	}
	// Keep GoJS dependency resolution in a private workspace even when
	// the script has no registered packages.
	if len(packages) != 0 || conf.captureGoJSFactory != nil {
		conf.scriptWorkFile, err = jitWorkspace(dir, srcDir, packages)
		if err != nil {
			return fmt.Errorf("llgo: prepare script packages: %w", err)
		}
		conf.LoaderBuildFlags = append(conf.LoaderBuildFlags, "-mod=readonly")
	}
	scriptCompiler.Lock()
	defer scriptCompiler.Unlock()
	_, err = Build(Invocation{Dir: dir, Args: []string{backing}, Config: conf})
	return err
}

func newJITConfig(ctx stdcontext.Context, runner string, stdout, stderr io.Writer) (*Config, error) {
	conf, err := jitConfig()
	if err != nil {
		return nil, err
	}
	if runner == "" {
		return nil, errors.New("llgo: missing JIT runner")
	}
	conf.jit = &jitRun{ctx: ctx, runner: runner, stdout: stdout, stderr: stderr}
	return conf, nil
}

func jitConfig() (*Config, error) {
	conf := NewDefaultConf(ModeRun)
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || conf.Goos != runtime.GOOS || conf.Goarch != runtime.GOARCH {
		return nil, errors.New("llgo: JIT requires a native darwin/arm64 build")
	}
	conf.PCLNMode, conf.PCLNModeSet = PCLNNone, true
	return conf, nil
}

func runJITProgram(ctx *context, pkg *packages.Package, allPkgs []Package) error {
	span := ctx.buildTrace.startCoordinator("jit "+pkg.PkgPath, nil)
	defer span.done()
	main := ctx.pkgs[pkg]
	if main == nil || main.LPkg == nil || main.CacheHit || main.ArchiveFile != "" {
		return errors.New("llgo: JIT requires a freshly compiled main module")
	}
	prep, err := planMainLink(ctx, pkg, allPkgs)
	if err != nil {
		return err
	}
	libs, err := jitLibraries(ctx.commands.dir, prep.linkArgs)
	if err != nil {
		return err
	}
	entry, _, err := buildMainEntry(ctx, pkg, prep, false)
	if err != nil {
		return err
	}
	program := jit.Program{
		Entry:     jitBitcode(entry.LPkg.Module()),
		Main:      jitBitcode(main.LPkg.Module()),
		Archives:  prep.archiveInputs,
		Libraries: libs,
	}
	if prep.gen.rtInit {
		program.GCInit = llssa.PkgRuntime + ".InitGC"
	}
	run := ctx.buildConf.jit
	if run.image != nil {
		return program.WriteImageTo(run.image, run.kind)
	}
	cmd := program.Command(run.ctx, run.runner, pkg.PkgPath)
	ctx.commands.configure(cmd)
	cmd.Stdout, cmd.Stderr = run.stdout, run.stderr
	// Build owns the temporary archives until the runner exits.
	return cmd.Run()
}

func jitBitcode(mod gllvm.Module) []byte {
	buf := gllvm.WriteBitcodeToMemoryBuffer(mod)
	defer buf.Dispose()
	return buf.Bytes()
}

// jitLibraries handles the Darwin runtime's -L and -l inputs. Let dyld find
// system libraries in the shared cache when there is no file on disk.
func jitLibraries(dir string, args []string) ([]string, error) {
	var dirs, libs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-O2" || arg == "-g":
			// Default cgo compilation options do not name link inputs.
			continue
		case arg == "-framework" && i+1 < len(args) && (args[i+1] == "CoreFoundation" || args[i+1] == "Security"):
			i++
			name := "/System/Library/Frameworks/" + args[i] + ".framework/" + args[i]
			if !slices.Contains(libs, name) {
				libs = append(libs, name)
			}
		case strings.HasPrefix(arg, "-L") && len(arg) > 2:
			path, err := filepath.Abs(resolvePath(dir, arg[2:]))
			if err != nil {
				return nil, err
			}
			dirs = append(dirs, path)
		case strings.HasPrefix(arg, "-l") && len(arg) > 2:
			name := "lib" + arg[2:] + ".dylib"
			if !slices.Contains(libs, name) {
				libs = append(libs, name)
			}
		default:
			return nil, fmt.Errorf("llgo: unsupported JIT linker argument %q", arg)
		}
	}
	for i, name := range libs {
		if filepath.IsAbs(name) {
			continue
		}
		for _, dir := range dirs {
			path := filepath.Join(dir, name)
			info, err := os.Stat(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			if err == nil && !info.IsDir() {
				libs[i] = path
				break
			}
		}
	}
	return libs, nil
}
