package ispx

import (
	"flag"
	"testing"
)

func TestCompiledRestart(t *testing.T) {
	old := flag.CommandLine
	runs := 0
	RegisterCompiled(func() {
		flag.Bool("v", false, "verbose")
		if _, err := Run(); err == nil {
			t.Fatal("accepted concurrent Run")
		}
		runs++
	})
	for i := 0; i < 2; i++ {
		if _, err := Run(); err == nil {
			t.Fatal("started before Build")
		}
		if err := Build(map[string][]byte{"assets/index.json": []byte("{}")}); err != nil {
			t.Fatal(err)
		}
		if code, err := Run(); code != 0 || err != nil {
			t.Fatalf("Run = %d, %v", code, err)
		}
		if flag.CommandLine != old {
			t.Fatal("flag set leaked across runs")
		}
		if err := Shutdown(); err != nil {
			t.Fatal(err)
		}
	}
	if runs != 2 {
		t.Fatalf("started %d games", runs)
	}
}
