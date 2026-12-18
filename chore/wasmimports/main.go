/*
 * Copyright (c) 2026 The XGo Authors (xgo.dev). All rights reserved.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Generate Go package type metadata for the browser from a js/wasm build.
package main

import (
	"archive/zip"
	"bytes"
	"flag"
	"fmt"
	"go/types"
	"os"
	"sort"

	"golang.org/x/tools/go/gcexportdata"
	"golang.org/x/tools/go/packages"
)

var native = flag.Bool("native", false, "include native layouts and LLGo compiler runtime declarations")
var handles = flag.Bool("handles", false, "preload named types and omit private struct state for opaque host handles")

func main() {
	output := flag.String("o", "", "output file (required)")
	dir := flag.String("dir", "", "working directory for Go package resolution")
	tags := flag.String("tags", "", "comma-separated Go build tags")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s -o file [-dir dir] [-tags tags] [-handles] [-native] package...\n", flag.CommandLine.Name())
		flag.PrintDefaults()
	}
	flag.Parse()
	if *output == "" || flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*output, *dir, *tags, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(output, dir, tags string, patterns []string) error {
	cfg := &packages.Config{
		Mode: packages.LoadTypes,
		Dir:  dir,
		Env:  append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0"),
	}
	if tags != "" {
		cfg.BuildFlags = []string{"-tags=" + tags}
	}
	full := nativeLayout()
	if full {
		if err := nativeOverlay(cfg); err != nil {
			return err
		}
	}
	// Load all roots together so shared dependencies have one type identity.
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return err
	}
	var roots []*types.Package
	seen := make(map[string]bool)
	for _, p := range pkgs {
		if len(p.Errors) != 0 {
			return p.Errors[0]
		}
		if p.Name == "main" {
			return fmt.Errorf("cannot import program %q", p.PkgPath)
		}
		if p.IllTyped || p.Types == nil || !p.Types.Complete() {
			return fmt.Errorf("cannot load types for %q", p.PkgPath)
		}
		// unsafe is supplied by go/types and cannot be exported.
		if p.Types == types.Unsafe || seen[p.PkgPath] {
			continue
		}
		seen[p.PkgPath] = true
		roots = append(roots, p.Types)
	}
	if len(roots) == 0 {
		return fmt.Errorf("no packages to export")
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].Path() < roots[j].Path() })
	if full {
		rt, err := runtimePackage(*cfg, tags)
		if err != nil {
			return err
		}
		if seen[rt.Path()] {
			return fmt.Errorf("reserved runtime package %q", rt.Path())
		}
		roots = append(roots, rt)
	}
	if *handles || full {
		prelude := handleTypes(roots, !full)
		if seen[prelude.Path()] {
			return fmt.Errorf("reserved type metadata package %q", prelude.Path())
		}
		roots = append([]*types.Package{prelude}, roots...)
	}
	var buf bytes.Buffer
	// Omit source positions so local paths are not embedded in the bundle.
	z := zip.NewWriter(&buf)
	for _, pkg := range roots {
		w, err := z.Create(pkg.Path() + ".gox")
		if err != nil {
			return err
		}
		if err := gcexportdata.Write(w, nil, pkg); err != nil {
			return fmt.Errorf("export %q: %w", pkg.Path(), err)
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	return os.WriteFile(output, buf.Bytes(), 0o644)
}
