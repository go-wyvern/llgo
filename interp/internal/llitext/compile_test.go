package llitext_test

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/xgo-dev/llgo/interp"
	"github.com/xgo-dev/llgo/interp/internal/llitext"
)

func compile(t *testing.T, src string) ([]byte, error) {
	t.Helper()
	c := interp.NewContext()
	host, err := c.CheckPackage("example.org/demo", map[string][]byte{
		"host.go": []byte(`package demo
type Sprite struct{}
func New(name string) *Sprite
func (s *Sprite) Move(n int)
func OnFrame(cb func(int))
func Tick(cb func())
func SetUsername(s string)
func CharAt(s string,i int) string
func Iround(n float64) int
func Values(a,b,c,d,e int)
func Log(args ...any)
func Sum(label string,x ...int) int
func Use(x Actor)
type Actor interface{ Main() }`),
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Imports = interp.Imports{host.Types.Path(): host.Types}
	p, err := c.CheckPackage("main", map[string][]byte{"script.go": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := p.BuildSSA()
	if err != nil {
		t.Fatal(err)
	}
	return llitext.Compile(pkg)
}

func TestCompile(t *testing.T) {
	tests := []struct {
		name, src string
		want      []string
	}{
		{"callback", `package main
import "example.org/demo"
func total(n int) int {
    x:=0
    for i:=0;i<n;i++{x+=i}
    return x
}
func main() {
    s:=demo.New("猫\x00\n")
    s.Move(total(5))
    demo.OnFrame(func(n int){ s.Move(n) })
}`, []string{"phi i64", "icmp slt", "call i64 @llgo_invoke", "example.org/demo.New", "Move", `\E7\8C\AB\00\0A\00`, "call i64 @llgo_string", "call i64 @llgo_closure", `@"main.main$1"(i64 %p0, i64 %p1, i64 %p2, i64 %p3, i64 %p4, i64 %p5)`}},
		{"empty capture", `package main
import "example.org/demo"
var n int
func init(){n=1}
func main(){ demo.Tick(func(){n++}) }`, []string{"call i64 @llgo_closure", `call i64 @"main.init"`, "private global i64 0"}},
		{"nested host calls", `package main
import "example.org/demo"
func main() {demo.SetUsername(demo.CharAt("LLGo", demo.Iround(1.7)))}
`, []string{"4610334938539176755", "example.org/demo.Iround", "example.org/demo.CharAt", "example.org/demo.SetUsername"}},
		{"heap capture", `package main
import "example.org/demo"
func f(n int){demo.Tick(func(){n++})}
func main(){f(1)}`, []string{"llgo.alloc", "call i64 @llgo_closure"}},
		{"embedded struct", `package main
import "example.org/demo"
type Inner struct{ N int }
func (p *Inner) Add(n int){ p.N+=n }
type Actor struct{Inner; *demo.Sprite; Label string}
var global Actor
func(s *Actor) Main() { s.Add(3);s.Move(s.N);demo.Log(s.Label,s.N);demo.Sum(s.Label,1,2,3) }
func main(){ s:=&Actor{Inner:Inner{N:2},Sprite:demo.New("cat")};global=*s;global.Main() }`, []string{"llgo.alloc", "llgo.box.int", "llgo.slice", `@"main.Actor.Main"`, `@"(*main.Inner).Add"`, "Move"}},
		{"nonempty host interface", `package main
import "example.org/demo"
type Cat struct{demo.Sprite; Count int}
func (s *Cat) Main(){s.Count++;s.Move(s.Count)}
func main(){demo.Use(new(Cat))}`, []string{"llgo.new.example.org/demo.Sprite", "llgo.interface.Cat", "main.Cat.Main"}},
		{"numbers", `package main
func f(i int8,j uint32) bool {
 a:=i*3
 b:=j>>8
 return float64(a) + 0.5 > float64(b) || a/2 == -1
}
func main(){f(-1, 8)}`, []string{"trunc i64", "sext i8", "zext i32", "lshr i64", "fadd double", "fcmp ogt", "sdiv i64"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ir, err := compile(t, tt.src)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range tt.want {
				if !bytes.Contains(ir, []byte(s)) {
					t.Fatalf("missing %q in:\n%s", s, ir)
				}
			}
			again, err := compile(t, tt.src)
			if err != nil || !bytes.Equal(ir, again) {
				t.Fatalf("unstable module: %v", err)
			}
			if exe, err := exec.LookPath("llvm-as"); err == nil {
				cmd := exec.Command(exe, "-o", "-", "-")
				cmd.Stdin = bytes.NewReader(ir)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
			}
		})
	}
}

func TestUnsupported(t *testing.T) {
	if _, err := llitext.Compile(nil); err == nil {
		t.Fatal("accepted nil package")
	}
	for _, src := range []string{
		"func f(a,b int)int{return a/b};func main(){}",
		"func main(){ defer main() }",
		"func main(){ go main() }",
		"func main(){var x []int; _=append(x, 1)}",
		"func main(){println(42)}",
		"import \"example.org/demo\";func main(){demo.Values(1,2,3,4,5)}",
		"import \"example.org/demo\"; func f(n int){a,b,d,e:=1,2,3,4;demo.Tick(func(){n+=a+b+d+e})};func main(){f(1)}",
	} {
		ir, err := compile(t, "package main\n"+src)
		if ir != nil || err == nil || !strings.Contains(err.Error(), "script.go:2:") || !strings.Contains(err.Error(), "unsupported") {
			t.Errorf("source %q: got %s, %v", src, ir, err)
		}
	}
}

func TestStaticDefer(t *testing.T) {
	const src = `package main
import "example.org/demo"
func main() {
    x:=42
    defer func() { if recover() != nil && x == 42 { demo.SetUsername("recovered") } }()
    %s
}
`
	for _, tt := range []struct{ body, flag string }{
		{`panic("probe")`, "1"}, {"", "0"},
	} {
		ir, err := compile(t, strings.Replace(src, "%s", tt.body, 1))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(ir, []byte(`call i64 @"main.main$1"(i64 %t0, i64 0, i64 0, i64 0, i64 `+tt.flag+", i64 0)")) || bytes.Contains(ir, []byte("call i64 @llgo_closure")) {
			t.Fatalf("expected direct defer of literal:\n%s", ir)
		}
	}
	for _, s := range []string{
		`panic("no handler")`,
		`defer func(){}(); panic(1)`,
		`defer func(){if recover()!=nil{}}();defer func(){}()`,
		`defer func(){x:=recover();println(x)}();panic(1)`,
		`if true {defer func(){}()};panic(1)`,
	} {
		if ir, err := compile(t, "package main;func main(){"+s+"}"); ir != nil || err == nil || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("expected rejection for %s: %s, %v", s, ir, err)
		}
	}
}
