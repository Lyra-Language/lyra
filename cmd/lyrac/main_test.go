package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestMain makes the package's tests independent of the shell that runs them — the same
// reason cmd/lyra-lsp has one (09/13). The example tests set `LYRA_STD` themselves and
// expect the prelude, so an exported `LYRA_NO_PRELUDE` failed seven of them on a machine
// where CI passes them; each test states the configuration it needs instead.
//
// With `LYRAC_TEST_AS_LYRAC` set, the test binary is lyrac itself, given the rest of its
// arguments: a test that signals a whole `lyrac run` process starts one this way
// (asLyrac).
func TestMain(m *testing.M) {
	if os.Getenv("LYRAC_TEST_AS_LYRAC") != "" {
		os.Exit(run(os.Args[1:]))
	}
	for _, name := range []string{"LYRA_STD", "LYRA_NO_PRELUDE"} {
		if err := os.Unsetenv(name); err != nil {
			panic(err)
		}
	}
	tmp, err := os.MkdirTemp("", "lyrac-test-lib")
	if err != nil {
		panic(err)
	}
	findAccessKit(tmp)
	code := m.Run()
	os.RemoveAll(tmp)
	os.Exit(code)
}

// findAccessKit puts the shim archives every program over `ui.sdl3` and `ui.gpu` links —
// liblyra-accesskit.a, liblyra-gpu.a, liblyra-wake.a, liblyra-menubar.a (`ui.sdl3` installs
// `App.menus` through it), liblyra-hittest.a, liblyra-dialog.a and liblyra-worker.a — and liblyra-draco (the 3D viewer's) on `LIBRARY_PATH`: build.sh's in
// build/lib when it has run, else each one's stub compiled into `tmp` (CI tests before it
// builds, and a test needs neither AccessKit nor a GPU) — the wake's own source, which needs
// nothing but a C compiler. A machine with no C compiler gets neither, and those
// programs say so when they link.
func findAccessKit(tmp string) {
	_, thisFile, _, _ := runtime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	built := filepath.Join(root, "build", "lib")
	path := []string{}
	for _, shim := range []struct{ archive, stub string }{
		{"liblyra-accesskit.a", filepath.Join(root, "bindings", "accesskit", "accesskit_stub.c")},
		{"liblyra-gpu.a", filepath.Join(root, "bindings", "gpu", "gpu_stub.c")},
		{"liblyra-wake.a", filepath.Join(root, "bindings", "wake", "wake.c")},
		{"liblyra-menubar.a", filepath.Join(root, "bindings", "menubar", "menubar_stub.c")},
		{"liblyra-hittest.a", filepath.Join(root, "bindings", "hittest", "hittest.c")},
		{"liblyra-dialog.a", filepath.Join(root, "bindings", "dialog", "dialog.c")},
		{"liblyra-worker.a", filepath.Join(root, "bindings", "worker", "worker.c")},
		{"liblyra-draco.a", filepath.Join(root, "bindings", "draco", "draco_stub.c")},
	} {
		if _, err := os.Stat(filepath.Join(built, shim.archive)); err == nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(built, strings.TrimSuffix(shim.archive, ".a")+sharedSuffix())); err == nil {
			continue // built shared (liblyra-draco, over C++ Draco)
		}
		obj := filepath.Join(tmp, shim.archive+".o")
		if exec.Command("cc", "-c", "-o", obj, shim.stub).Run() == nil &&
			exec.Command("ar", "rcs", filepath.Join(tmp, shim.archive), obj).Run() == nil &&
			len(path) == 0 {
			path = append(path, tmp)
		}
	}
	path = append(path, built)
	if old := os.Getenv("LIBRARY_PATH"); old != "" {
		path = append(path, old)
	}
	os.Setenv("LIBRARY_PATH", strings.Join(path, string(os.PathListSeparator)))
	// A shared library there (liblyra-draco, which carries the C++ runtime) is found at run
	// time by the rpath lyrac adds to an install's `lib/` — but the tests' root is the
	// repository, whose `lib/` is `build/lib`, so a program built here is told where it is.
	loader := "LD_LIBRARY_PATH"
	if runtime.GOOS == "darwin" {
		loader = "DYLD_LIBRARY_PATH"
	}
	if old := os.Getenv(loader); old != "" {
		built += string(os.PathListSeparator) + old
	}
	os.Setenv(loader, built)
}

// sharedSuffix is a shared library's file suffix on this machine.
func sharedSuffix() string {
	if runtime.GOOS == "darwin" {
		return ".dylib"
	}
	return ".so"
}
