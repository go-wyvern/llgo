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

package main

import (
	"bytes"
	"go/types"
	"os"
	"path/filepath"
	"testing"

	"github.com/xgo-dev/llgo/interp"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	for name, src := range map[string]string{
		"go.mod":     "module example.org/test\n\ngo 1.23\n",
		"dep/dep.go": "package dep; type Box[T any] struct{ V T }",
		"a/a_js_wasm.go": `//go:build demo

package a
import "example.org/test/dep"
var Value dep.Box[string]`,
		"b/b.go": `package b
import "example.org/test/dep"
var Other dep.Box[string]`,
		"cmd/c.go":    "package main; func main() {}",
		"broken/b.go": "package broken; var Bad int = false",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	out := filepath.Join(dir, "imports.zip")
	if err := run(out, dir, "demo", []string{"./b", "unsafe", "./a", "./b"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := interp.ReadImports(data)
	if err != nil {
		t.Fatal(err)
	}
	a, b := roots["example.org/test/a"], roots["example.org/test/b"]
	if len(roots) != 2 || a == nil || b == nil {
		t.Fatalf("unexpected roots: %v", roots)
	}
	v := a.Scope().Lookup("Value")
	w := b.Scope().Lookup("Other")
	if v == nil || w == nil || !types.Identical(v.Type(), w.Type()) {
		t.Fatalf("shared generic type lost: %v, %v", v, w)
	}
	if v.Pos().IsValid() {
		t.Fatal("archive should omit local source positions")
	}
	if _, err := roots.Import("example.org/test/dep"); err == nil {
		t.Fatal("transitive dependency should not be importable")
	}
	if err := run(out, dir, "demo", []string{"./a", "./b"}); err != nil {
		t.Fatal(err)
	}
	if again, err := os.ReadFile(out); err != nil || !bytes.Equal(again, data) {
		t.Fatalf("archive changed with input order: %v", err)
	}
	for _, path := range []string{"./broken", "unsafe", "./missing", "./cmd", "./a"} {
		if err := run(out, dir, "", []string{path}); err == nil {
			t.Errorf("unexpected success for %s", path)
		}
	}
}
