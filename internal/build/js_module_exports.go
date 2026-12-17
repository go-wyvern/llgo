package build

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// jsModuleExports selects symbols by their Go package, not by the archive
// that happens to define them. Archives can contain generic instantiations
// and weak type descriptors belonging to other packages.
func jsModuleExports(archives, packages []string) ([]string, error) {
	if len(archives) == 0 || len(packages) == 0 {
		return nil, nil
	}
	nm := siblingTool(os.Getenv("LLVM_CONFIG"), "llvm-nm")
	if nm == "" {
		nm = "llvm-nm"
	}
	names := make(map[string]none)
	// Bound command line and output sizes for hosts with many packages.
	for batch := range slices.Chunk(archives, 32) {
		args := []string{"--extern-only", "--defined-only", "--format=just-symbols", "--no-sort"}
		cmd := exec.Command(nm, append(args, batch...)...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("llgo: inspect Wasm host archives: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		for line := range bytes.SplitSeq(out, []byte{'\n'}) {
			name := string(bytes.TrimSuffix(line, []byte{'\r'}))
			if name != "" && !strings.HasSuffix(name, ":") && jsModulePackageSymbol(name, packages) {
				names[name] = none{}
			}
		}
	}
	var flags []string
	for _, name := range slices.Sorted(maps.Keys(names)) {
		// -Wl, splits generic type lists at commas.
		flags = append(flags, "-Xlinker", "--export="+name)
	}
	return flags, nil
}

func jsModulePackageSymbol(name string, packages []string) bool {
	// ssa/abi.Builder.TypeName wraps named descriptors (_llgo_pkg.T)
	// in pointer, array, slice, map and channel type constructors.
	descriptor := strings.HasPrefix(name, "_llgo_") || strings.HasPrefix(name, "*") ||
		strings.HasPrefix(name, "[") || strings.HasPrefix(name, "map[") ||
		strings.HasPrefix(name, "chan ") || strings.HasPrefix(name, "chan<- ") ||
		strings.HasPrefix(name, "<-chan ")
	if descriptor {
		// Unnamed method signatures and basic types have no package
		// prefix, but interface method matching compares their pointers.
		base := strings.TrimLeft(name, "*")
		if strings.HasPrefix(base, "_llgo_func$") && !strings.HasSuffix(base, "$params") {
			return true
		}
		if strings.HasPrefix(base, "_llgo_") && !strings.ContainsAny(base, ".$/") {
			return true
		}
	}
	for _, pkg := range packages {
		if strings.HasPrefix(name, pkg+".") || (descriptor && strings.Contains(name, "_llgo_"+pkg+".")) {
			return true
		}
	}
	return false
}
