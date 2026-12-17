package build

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestJSModulePackageSymbol(t *testing.T) {
	pkgs := []string{"example.org/host", "math"}
	for _, name := range []string{
		"example.org/host.init", "example.org/host.Total", "example.org/host.Next",
		"example.org/host.Value.Method", "example.org/host.(*Box).Set",
		"example.org/host.Pair[int,string]", "_llgo_example.org/host.Value",
		"*[2][]*_llgo_example.org/host.Value", "map[_llgo_string]*_llgo_example.org/host.Value",
		"[]_llgo_uint8", "[2]_llgo_int", "chan _llgo_int", "map[_llgo_string]_llgo_int",
		"chan _llgo_example.org/host.Value", "math.Sqrt", "_llgo_int", "*_llgo_bool", "_llgo_func$abc",
	} {
		if !jsModulePackageSymbol(name, pkgs) {
			t.Errorf("missing host symbol %q", name)
		}
	}
	for _, name := range []string{
		"example.org/hostextra.Next", "example.org/host/internal.Child", "math/bits.Add",
		"other.org/host.Next", "other.Func[example.org/host.Box]", "_llgo_other.Box[example.org/host.Box]",
		"[]_llgo_example.org/hostextra.Value", "llvm_gc_root_chain", "__llgo_noscan_string$abc", "_llgo_func$abc$params",
	} {
		if jsModulePackageSymbol(name, pkgs) {
			t.Errorf("unexpected host symbol %q", name)
		}
	}
}

func TestJSModuleExports(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a shell script")
	}
	dir := t.TempDir()
	t.Setenv("LLVM_CONFIG", filepath.Join(dir, "llvm-config"))
	const script = `#!/bin/sh
test "$1 $2 $3 $4" = "--extern-only --defined-only --format=just-symbols --no-sort" || exit 1
test "$5" = "host archive.a" || { echo "invalid archive" >&2; exit 1; }
printf '%s\r\n' 'host.o:' host.init host.init 'host.Pair[string,int]' 'host.(*Box).Set' other.init
`
	if err := os.WriteFile(filepath.Join(dir, "llvm-nm"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	pkgs := []string{"host"}
	got, err := jsModuleExports([]string{"host archive.a"}, pkgs)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"-Xlinker", "--export=host.(*Box).Set",
		"-Xlinker", "--export=host.Pair[string,int]",
		"-Xlinker", "--export=host.init",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("exports = %q, want %q", got, want)
	}
	if _, err := jsModuleExports([]string{"missing.a"}, pkgs); err == nil || !strings.Contains(err.Error(), "invalid archive") {
		t.Fatalf("missing llvm-nm error: %v", err)
	}
}
