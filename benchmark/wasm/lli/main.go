// Command lli probes the LLVM interpreter with a self-contained LLGo kernel.
// It deliberately does not use the native JIT or link a second Go runtime.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/xgo-dev/llgo/internal/build"
	"github.com/xgo-dev/llgo/internal/optlevel"
	"github.com/xgo-dev/llvm"
)

const entry = "main.Step"

func main() {
	out := flag.String("out", "step", "output prefix for .ll and .bc")
	wasm := flag.Bool("wasm", false, "emit browser IR instead of running on this machine")
	opt := flag.Bool("O2", false, "optimize the kernel before saving both IR forms")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: lli [-wasm] [-O2] [-out prefix] ./path/to/kernel")
		os.Exit(2)
	}
	if err := generate(flag.Arg(0), *out, *wasm, *opt); err != nil {
		fail(err)
	}
	if !*wasm {
		if err := interpret(*out+".bc", func(step func(int32) int32) {
			for _, n := range []int32{0, 42, -1, 42} {
				fmt.Println(n, step(n))
			}
		}); err != nil {
			fail(err)
		}
	}
}

func fail(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }

func generate(pkg, prefix string, wasm, optimize bool) error {
	cfg := build.NewDefaultConf(build.ModeGen)
	cfg.ForceRebuild = true
	cfg.GenLL = true
	if optimize {
		cfg.OptLevel = optlevel.O2
	}
	cfg.PCLNMode, cfg.PCLNModeSet = build.PCLNNone, true
	if wasm {
		cfg.Goos, cfg.Goarch = "js", "wasm"
		cfg.Tags = "llgo.dylink,llgo.wasm.nocallers"
	}
	pkgs, err := build.Build(build.Invocation{Args: []string{pkg}, Config: cfg})
	if err != nil {
		return err
	}
	if len(pkgs) != 1 || pkgs[0].LPkg == nil {
		return fmt.Errorf("expected one LLGo package")
	}
	p := pkgs[0].LPkg
	defer p.Prog.Dispose()
	m := p.Module()
	// Retain the entry and its callees, dropping unrelated startup code.
	for f := m.FirstFunction(); !f.IsNil(); f = llvm.NextFunction(f) {
		if !f.IsDeclaration() && f.Name() != entry {
			f.SetLinkage(llvm.InternalLinkage)
		}
	}
	for g := m.FirstGlobal(); !g.IsNil(); g = llvm.NextGlobal(g) {
		if !g.IsDeclaration() {
			g.SetLinkage(llvm.InternalLinkage)
		}
	}
	opts := llvm.NewPassBuilderOptions()
	defer opts.Dispose()
	passes := "globaldce,"
	if optimize {
		passes += "default<O2>,"
	}
	if err := m.RunPasses(passes+"strip-dead-prototypes,verify", llvm.TargetMachine{}, opts); err != nil {
		return err
	}
	if err := check(m); err != nil {
		return err
	}
	if err := os.WriteFile(prefix+".ll", []byte(m.String()), 0644); err != nil {
		return err
	}
	buf := llvm.WriteBitcodeToMemoryBuffer(m)
	defer buf.Dispose()
	return os.WriteFile(prefix+".bc", buf.Bytes(), 0644)
}

func check(m llvm.Module) error {
	i32 := m.Context().Int32Type()
	fn := m.NamedFunction(entry)
	if fn.IsNil() || fn.IsDeclaration() || fn.GlobalValueType() != llvm.FunctionType(i32, []llvm.Type{i32}, false) {
		return fmt.Errorf("expected func Step(int32) int32 in package main")
	}
	for f := m.FirstFunction(); !f.IsNil(); f = llvm.NextFunction(f) {
		if f.IsDeclaration() && f.IntrinsicID() == 0 {
			return fmt.Errorf("unresolved function %s", f.Name())
		}
	}
	for g := m.FirstGlobal(); !g.IsNil(); g = llvm.NextGlobal(g) {
		if g.IsDeclaration() {
			return fmt.Errorf("unresolved global %s", g.Name())
		}
	}
	return nil
}

// interpret reloads trusted, host-targeted bitcode into a fresh context.
func interpret(path string, run func(func(int32) int32)) error {
	ctx := llvm.NewContext()
	defer ctx.Dispose()
	m, err := ctx.ParseBitcodeFile(path)
	if err != nil {
		return err
	}
	if err := check(m); err != nil {
		m.Dispose()
		return err
	}
	fn := m.NamedFunction(entry)
	llvm.LinkInInterpreter()
	ee, err := llvm.NewInterpreter(m) // takes ownership of m
	if err != nil {
		return err
	}
	defer ee.Dispose()
	run(func(seed int32) int32 {
		arg := llvm.NewGenericValueFromInt(ctx.Int32Type(), uint64(uint32(seed)), false)
		defer arg.Dispose()
		v := ee.RunFunction(fn, []llvm.GenericValue{arg})
		defer v.Dispose()
		return int32(v.Int(false))
	})
	return nil
}
