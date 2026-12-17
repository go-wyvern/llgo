package interp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

func TestLoadFile(t *testing.T) {
	const src = "package main\nfunc main() {}"
	c := NewContext()
	c.Dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(c.Dir, "app.go"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	data := []byte(src)
	buf := bytes.NewBufferString(src)
	for _, input := range []any{nil, src, data, buf, strings.NewReader(src)} {
		p, err := c.LoadFile("app.go", input)
		if err != nil {
			t.Fatalf("%T: %v", input, err)
		}
		data[0] = 'x'
		if p.filename != "app.go" || string(p.source) != src {
			t.Fatalf("%T: unexpected package %q %q", input, p.filename, p.source)
		}
		data[0] = 'p'
	}
	if buf.String() != src {
		t.Fatal("consumed caller's buffer")
	}
	if _, err := c.LoadFile("missing.go", nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := c.LoadFile("bad.go", iotest.ErrReader(io.ErrUnexpectedEOF)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("reader: %v", err)
	}
	for _, in := range []any{
		"package main; func main(",
		"package other",
		"package main",
		"package main;type T int;func (T) main(){}",
		"package main;func main(a int){}",
		"package main;func main()int{return 0}",
		3, (*bytes.Buffer)(nil),
	} {
		if _, err := c.LoadFile("bad.go", in); err == nil || !strings.Contains(err.Error(), "bad.go") {
			t.Errorf("error for %T: %v", in, err)
		}
	}
	if _, err := c.LoadFile("app.txt", src); err == nil {
		t.Fatal("accepted non-Go file")
	}
}

func TestInvalidInput(t *testing.T) {
	c := NewContext()
	if _, err := c.NewInterp(nil); err == nil {
		t.Fatal("nil package")
	}
	if _, err := c.NewInterp(&Package{}); err == nil {
		t.Fatal("uninitialized package")
	}
	if _, err := c.RunInterp(nil, "app", nil); err == nil {
		t.Fatal("nil interpreter")
	}
	if code, err := c.RunFile("app.go", "invalid source", nil); code != 2 || err == nil {
		t.Fatalf("syntax error: %d %v", code, err)
	}
	if _, err := NewContext(1).LoadInterp("app.go", "package main; func main(){}"); err == nil || !strings.Contains(err.Error(), "unsupported mode") {
		t.Fatalf("unsupported mode: %v", err)
	}
}

func TestInvalidIRInput(t *testing.T) {
	if ir, err := NewContext().CompileIR("bad.go", []byte("package main; func main(")); ir != nil || err == nil || !strings.Contains(err.Error(), "bad.go") {
		t.Fatalf("syntax error: %d bytes, %v", len(ir), err)
	}
	c := NewContext(1)
	if ir, err := c.CompileIR("main.go", []byte("package main; func main(){}")); ir != nil || err == nil || !strings.Contains(err.Error(), "unsupported mode") {
		t.Fatalf("CompileIR with unsupported mode: %d bytes, %v", len(ir), err)
	}
	if _, err := c.RunIR(nil); err == nil || !strings.Contains(err.Error(), "unsupported mode") {
		t.Fatalf("RunIR with unsupported mode: %v", err)
	}
}

type testProgram struct{ called, closed bool }

func (p *testProgram) RunAs(context.Context, string, ...string) (int, error) {
	p.called = true
	return 0, nil
}
func (*testProgram) Shutdown()      {}
func (p *testProgram) Close() error { p.closed = true; return nil }

func TestContextOwnership(t *testing.T) {
	c := NewContext()
	guest := new(testProgram)
	i := &Interp{owner: c, prog: guest}
	if _, err := NewContext().RunInterp(i, "other", nil); err == nil {
		t.Fatal("accepted another context's interpreter")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.RunContext = ctx
	if code, err := c.RunInterp(i, "app", nil); code != -1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled: %v", err)
	}
	i.UnsafeRelease()
	if guest.called || !guest.closed {
		t.Fatalf("unexpected program state: %+v", guest)
	}
}

func TestIRTarget(t *testing.T) {
	c := NewContext()
	c.Target = "unknown"
	if ir, err := c.CompileIR("main.go", []byte("package main; func main() {}")); ir != nil || err == nil || !strings.Contains(err.Error(), "unknown IR target") {
		t.Fatalf("unexpected target accepted: %d, %v", len(ir), err)
	}
	c.Target = TargetJSWasm
	if _, err := c.LoadInterp("main.go", "package main; func main() {}"); err == nil || !strings.Contains(err.Error(), "CompileIR") {
		t.Fatalf("target ignored: %v", err)
	}
}
