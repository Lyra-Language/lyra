package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// The boids example and its plain-array twin agree on the flock they simulate. Both seed the
// same way and run the same rules — `boids.lyra` over `std.ecs` stores, `plain.lyra` over
// plain arrays — and because the stores walk their birds and hunters in the order the arrays
// hold them, the two do the same arithmetic in the same order and end in the same place. The
// hunters' catches and the flock's centroid after the same steps are the run's fingerprint:
// the two examples agree on it, and each agrees with itself run again. The hunters must have
// caught something, or the chase and the flight from it went untested. The simulation touches no GPU and no window, so this runs
// anywhere; the drawing is what `--check` and the gpu3d instance tests are for.
func TestRun_BoidsTwinAgreesWithPlainArrays(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	first := benchFingerprint(t, root, "boids.lyra")
	second := benchFingerprint(t, root, "boids.lyra")
	plain := benchFingerprint(t, root, "plain.lyra")
	if first != second {
		t.Errorf("boids run twice: %q then %q", first, second)
	}
	if first != plain {
		t.Errorf("boids %q, plain-array twin %q", first, plain)
	}
	if strings.HasPrefix(first, "catches 0 ") {
		t.Errorf("the hunters caught nothing: %q", first)
	}
}

// benchFingerprint runs one boids example's `--bench` and answers what follows its time: the
// hunters' catches and the flock's centroid.
func benchFingerprint(t *testing.T, root string, file string) string {
	t.Helper()
	src := filepath.Join(root, "examples", "boids", file)
	stdout, stderr, code := captureRun(t, "run", src, "--", "--bench")
	if code != 0 {
		t.Fatalf("running %s exited %d\nstderr: %s", file, code, stderr)
	}
	line := strings.TrimSpace(stdout)
	mark := "ns "
	at := strings.Index(line, mark)
	if at < 0 || !strings.Contains(line, "centroid ") {
		t.Fatalf("%s printed no time and centroid:\n%s", file, line)
	}
	return line[at+len(mark):]
}
