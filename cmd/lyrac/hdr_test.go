package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// std.hdr reads Radiance HDR files built here byte by byte: a narrow image's flat rows, a
// wide one's run-length encoded rows (runs and literal stretches in every channel, a row
// beginning with a literal run of one), and a header with comments and the format named — and
// the viewer's own environment, Poly Haven's San Giuseppe Bridge, whose size and first pixel
// are checked (the pixel as a separate decoder reads it). A pixel is its mantissas times 2^(exponent - 136), so exponents from 126 make every
// value a whole number of 1024ths, which the program prints. XYZE pixels, another orientation,
// the older run-length scheme, a row whose run overflows it, a file cut short and a file that
// is no HDR at all are refused, each saying why.
func TestRun_HdrReadsFlatAndRunLengthRows(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()

	var files []string
	var want []string
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name+".hdr")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
		return path
	}
	header := func(w, h int) []byte {
		return fmt.Appendf(nil, "#?RADIANCE\n# made by hdr_test.go\nFORMAT=32-bit_rle_rgbe\nEXPOSURE=1.0\n\n-Y %d +X %d\n", h, w)
	}
	// A pixel's four bytes, and what the program prints for it: each mantissa in 1024ths.
	pixel := func(i int) [4]byte {
		e := byte(0)
		if i%5 != 3 {
			e = byte(126 + i%13)
		}
		return [4]byte{byte(i * 37 % 256), byte(i * 91 % 256), byte(i * 13 % 256), e}
	}
	expect := func(w, h int, px [][4]byte) {
		line := fmt.Sprintf("%dx%d", w, h)
		for _, p := range px {
			for c := range 3 {
				v := 0
				if p[3] != 0 {
					v = int(p[c]) << (int(p[3]) - 126)
				}
				line += fmt.Sprintf(" %d", v)
			}
		}
		want = append(want, line)
	}
	refuse := func(name string, data []byte, why string) {
		write(name, data)
		want = append(want, "error: "+why)
	}

	// Flat: 3 × 2, too narrow to be run-length encoded.
	{
		var px [][4]byte
		data := header(3, 2)
		for i := range 6 {
			p := pixel(i)
			px = append(px, p)
			data = append(data, p[:]...)
		}
		write("flat", data)
		expect(3, 2, px)
	}
	// Run-length encoded: 20 × 3, each channel of each row a run of 6, 5 literals, a run of
	// 3 and 6 literals — and the first row starting with a literal of one.
	{
		const w, h = 20, 3
		px := make([][4]byte, w*h)
		data := header(w, h)
		for y := range h {
			row := make([][4]byte, w)
			for x := range row {
				row[x] = pixel(y*w + x)
			}
			// Make the runs: pixels 0–5 one value, 11–13 another, in every channel.
			for x := 1; x < 6; x++ {
				row[x] = row[0]
			}
			for x := 12; x < 14; x++ {
				row[x] = row[11]
			}
			copy(px[y*w:], row)
			data = append(data, 2, 2, byte(w>>8), byte(w&255))
			for c := range 4 {
				ch := func(x int) byte { return row[x][c] }
				if y == 0 {
					data = append(data, 1, ch(0), 128+5, ch(1))
				} else {
					data = append(data, 128+6, ch(0))
				}
				data = append(data, 5, ch(6), ch(7), ch(8), ch(9), ch(10))
				data = append(data, 128+3, ch(11))
				data = append(data, 6)
				for x := 14; x < 20; x++ {
					data = append(data, ch(x))
				}
			}
		}
		write("rle", data)
		expect(w, h, px)
	}
	// The viewer's environment: its size, and its first pixel as an image viewer reads it.
	env := filepath.Join(root, "examples", "gpu3d", "environment.hdr")
	files = append(files, env)
	want = append(want, "2048x1024 200 290 462")

	refuse("xyze", []byte("#?RADIANCE\nFORMAT=32-bit_rle_xyze\n\n-Y 1 +X 1\n\x80\x80\x80\x80"), "32-bit_rle_xyze")
	refuse("flipped", []byte("#?RADIANCE\n\n+Y 1 +X 1\n\x80\x80\x80\x80"), "only -Y height +X width")
	refuse("old-rle", append(header(2, 2), 1, 1, 1, 4, 9, 9, 9, 9), "older run-length")
	refuse("overflow", append(header(8, 1), 2, 2, 0, 8, 128+9, 7), "overflows the row")
	refuse("short", append(header(3, 2), 1, 2, 3, 4), "past the end")
	refuse("not-hdr", []byte("P6\n1 1\n255\n\x00\x00\x00"), "not a Radiance HDR file")

	var calls []string
	for _, f := range files {
		calls = append(calls, fmt.Sprintf("  show(%q)", f))
	}
	src := filepath.Join(dir, "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.io.{ read_bytes }
import std.hdr.{ read_hdr }

let main = () -> void => {
`+strings.Join(calls, "\n")+`
}

let show = (path: string) -> void => {
  match read_hdr(read_bytes(path).unwrap_or([])) {
    Err(why) => println("error: ${why}"),
    Ok(image) => {
      var line = "${image.width}x${image.height}"
      let shown = if image.width * image.height > 64 { 1 } else { image.width * image.height }
      for i in 0..<shown * 3 { line = "${line} ${(image.rgb[i] * 1024.0).floor()}" }
      println(line)
    },
  }
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := captureRun(t, "run", src)
	if code != 0 {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}
	got := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(got) != len(want) {
		t.Fatalf("%d lines, want %d:\n%s", len(got), len(want), stdout)
	}
	for i := range want {
		name := filepath.Base(files[i])
		if why, isError := strings.CutPrefix(want[i], "error: "); isError {
			if !strings.HasPrefix(got[i], "error: ") || !strings.Contains(got[i], why) {
				t.Errorf("%s: got %q, want an error saying %q", name, got[i], why)
			}
			continue
		}
		if got[i] != want[i] {
			t.Errorf("%s:\n got %s\nwant %s", name, got[i], want[i])
		}
	}
}
