package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// **A program's entry point is its own file's `main`, whatever an imported module declares
// by that name** (12/07). The entry point was the first top-level `main` in the program, and
// imported modules' declarations come before the entry file's, so a library keeping a scratch
// `main` (std/svg/render.lyra's) ran in place of every importing program's — silently, its
// output where the program's should be. The library's `main` is an ordinary private function
// of its module, and here, called from the program through a public one, still runs as one.
func TestExec_ImportedModulesMainIsNotTheEntryPoint(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()
	files := map[string]string{
		"lib.lyra": `module lib

/// What the library's own main prints, called as a plain function.
pub let run_lib_main = () -> void => main()

let main = () -> void => println("the library's main")
`,
		"prog.lyra": `import lib.{ run_lib_main }

let main = () -> void => {
  println("the program's main")
  run_lib_main()
}
`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stdout, stderr, code := captureRun(t, "run", filepath.Join(dir, "prog.lyra"))
	if code != 0 {
		t.Fatalf("running exited %d\nstderr: %s", code, stderr)
	}
	want := "the program's main\nthe library's main"
	if got := strings.TrimSpace(stdout); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
