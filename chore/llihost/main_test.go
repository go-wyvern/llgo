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
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOWORK", "off")
	for name, src := range map[string]string{
		"go.mod":         "module github.com/xgo-dev/llgo\n\ngo 1.23\n",
		"interp/host.go": "package interp; func RegisterLLIFunc(string, any) {}; func RegisterLLIType(string, any) {}",
		"a/a_js_wasm.go": `//go:build demo

package same
func Read() {}
func helper() {}
func Generic[T any](v T) T { return v }
type Object struct{}
func (Object) Method() {}
var Var = Read`,
		"b/b.go":      "package same; func Read() {}; func Open() {}",
		"cmd/main.go": "package main; func main() {}; func Start() {}",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "generated_js_wasm.go")
	generate := func(only string, patterns ...string) []byte {
		t.Helper()
		if err := run(out, dir, "demo", "bindings", only, patterns); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	all := generate("", "./b", "./a", "./cmd", "unsafe", "./b")
	if !bytes.Contains(all, []byte("interp.RegisterLLIType(")) || bytes.Count(all, []byte("interp.RegisterLLIFunc(")) != 3 || !bytes.Equal(all, generate("", "./a", "./b")) {
		t.Fatalf("unexpected registrations:\n%s", all)
	}
	cmd := exec.Command("go", "build", "-tags=demo", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	single := generate("Open", "./a", "./b")
	if !bytes.Contains(single, []byte(`"github.com/xgo-dev/llgo/b.Open"`)) || bytes.Contains(single, []byte("llgo/a")) || bytes.Contains(single, []byte("Read")) {
		t.Fatalf("unexpected filter result:\n%s", single)
	}
	if err := run(out, dir, "demo", "bindings", "Generic", []string{"./a"}); err == nil {
		t.Fatal("selected a generic function")
	}
}
