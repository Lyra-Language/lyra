package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// The boids example and its plain-array twin agree on the flock they simulate. Both seed the
// same way and run the same rules — `boids.lyra` over `std.ecs` stores, `plain.lyra` over two
// plain `[]Vec3` arrays — and because a store keeps a bird's place and velocity at the same
// index, the two do the same arithmetic in the same order and end in the same place. The
// centroid after the same steps is the run's fingerprint: the two examples agree on it, and
// each agrees with itself run again. The simulation touches no GPU and no window, so this runs
// anywhere; the drawing is what `--check` and the gpu3d instance tests are for.
func TestRun_BoidsTwinAgreesWithPlainArrays(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	first := benchCentroid(t, root, "boids.lyra")
	second := benchCentroid(t, root, "boids.lyra")
	plain := benchCentroid(t, root, "plain.lyra")
	if first != second {
		t.Errorf("boids run twice: %q then %q", first, second)
	}
	if first != plain {
		t.Errorf("boids centroid %q, plain-array twin %q", first, plain)
	}
}

// benchCentroid runs one boids example's `--bench` and answers the flock's centroid.
func benchCentroid(t *testing.T, root string, file string) string {
	t.Helper()
	src := filepath.Join(root, "examples", "boids", file)
	stdout, stderr, code := captureRun(t, "run", src, "--", "--bench")
	if code != 0 {
		t.Fatalf("running %s exited %d\nstderr: %s", file, code, stderr)
	}
	line := strings.TrimSpace(stdout)
	mark := "centroid "
	at := strings.LastIndex(line, mark)
	if at < 0 {
		t.Fatalf("%s printed no centroid:\n%s", file, line)
	}
	return line[at+len(mark):]
}
