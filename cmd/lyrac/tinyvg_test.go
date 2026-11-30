package main

import (
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// std.tinyvg reads every part of the format as the specification (https://tinyvg.tech/)
// writes it: each coordinate range at its scale, each colour encoding, all ten commands,
// the three styles, every path instruction with and without its line width, VarUInts of
// one to five bytes (the specification's own examples), and the outline commands' count
// packed beside the line's style. Each file is built here, byte by byte, and its parsed
// value printed in full; the malformed ones are refused, each saying why.
func TestRun_TinyVgReadsEveryCommand(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()

	var files []string
	var want []string
	add := func(name string, data []byte, lines ...string) {
		path := filepath.Join(dir, name+".tvg")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
		want = append(want, "== "+name)
		want = append(want, lines...)
	}

	// Every command once, 16-bit units at scale 2 (quarters), RGBA 8888.
	w := newTvg(2, 16, 0, 40, 30, rgba8888(0xff0000ff, 0x00ff0080))
	w.command(1, 0).count(3).varUint(1).points(1, 2, 3.25, -4, 5.5, 6)
	w.command(2, 1).count(2).point(0, 0).point(10, 0).varUint(0).varUint(1).rect(1, 2, 3, 4).rect(5, 6, 7, 8)
	w.command(3, 2).count(2).point(5, 5).point(5, 0).varUint(1).varUint(0).
		count(2).count(1).
		point(1, 1).
		tag(0, false).point(2, 2).
		tag(1, true).unit(1.5).unit(3).
		point(4, 4).
		tag(6, false)
	w.command(4, 0).count(2).varUint(0).unit(0.5).point(0, 0).point(1, 1).point(2, 2).point(3, 3)
	w.command(5, 0).count(3).varUint(1).unit(1).points(0, 0, 4, 0, 4, 4)
	w.command(6, 0).count(2).varUint(0).unit(0.25).points(0, 0, 4, 0)
	w.command(7, 0).count(1).varUint(1).unit(2).
		count(5).
		point(0, 0).
		tag(2, false).unit(-1.75).
		tag(3, false).point(1, 2).point(3, 4).point(5, 6).
		tag(4, true).unit(0.75).flags(true, false).unit(10).point(7, 8).
		tag(5, false).flags(false, true).unit(6).unit(3).unit(-30).point(9, 10).
		tag(7, false).point(11, 12).point(13, 14)
	w.command(8, 0).outlineCount(3, 1).varUint(0).point(0, 0).point(1, 0).varUint(1).varUint(0).unit(1.25).
		points(0, 0, 8, 0, 8, 8)
	w.command(9, 2).outlineCount(1, 0).point(0, 0).point(0, 9).varUint(1).varUint(0).varUint(1).unit(0.5).
		rect(1, 1, 2, 2)
	w.command(10, 0).outlineCount(1, 2).varUint(1).point(3, 3).point(6, 3).varUint(0).varUint(1).unit(1).
		count(1).point(3, 3).tag(0, false).point(6, 6)
	add("every-command", w.end(),
		"header 40x30 scale 2 bits 16 rgba8888",
		"color 1 0 0 1",
		"color 0 1 0 0.5019608",
		"fill_polygon flat(1) (1 2) (3.25 -4) (5.5 6)",
		"fill_rectangles linear(0 0 - 10 0, 0 1) [1 2 3 4] [5 6 7 8]",
		"fill_path radial(5 5 - 5 0, 1 0) {1 1: line(2 2) horizontal(3)/1.5} {4 4: close}",
		"draw_lines flat(0) 0.5 (0 0)-(1 1) (2 2)-(3 3)",
		"draw_line_loop flat(1) 1 (0 0) (4 0) (4 4)",
		"draw_line_strip flat(0) 0.25 (0 0) (4 0)",
		"draw_line_path flat(1) 2 {0 0: vertical(-1.75) cubic(1 2, 3 4, 5 6) arc(large=true sweep=false 10 7 8)/0.75 ellipse(large=false sweep=true 6 3 -30 9 10) quadratic(11 12, 13 14)}",
		"outline_fill_polygon flat(0) linear(0 0 - 1 0, 1 0) 1.25 (0 0) (8 0) (8 8)",
		"outline_fill_rectangles radial(0 0 - 0 9, 1 0) flat(1) 0.5 [1 1 2 2]",
		"outline_fill_path flat(1) radial(3 3 - 6 3, 0 1) 1 {3 3: line(6 6)}",
	)

	// 8-bit units at scale 0, RGB 565: red's five bits at the bottom, blue's at the top.
	r := newTvg(0, 8, 1, 200, 100, rgb565(0x001f, 0x07e0, 0xf800, 0x0010))
	r.command(1, 0).count(3).varUint(3).points(-128, 127, 0, 0, 255-256, 1)
	add("reduced-565", r.end(),
		"header 200x100 scale 0 bits 8 rgb565",
		"color 1 0 0 1",
		"color 0 1 0 1",
		"color 0 0 1 1",
		"color 0.516129 0 0 1",
		"fill_polygon flat(3) (-128 127) (0 0) (-1 1)",
	)

	// 32-bit units at scale 15, the most four bits hold, RGBA f32 past 0–1 as scRGB may be;
	// the width and height are 32 bits too.
	e := newTvg(15, 32, 2, 70000, 3, rgbaF32(1.5, -0.25, 0.5, 1))
	e.command(4, 0).count(1).varUint(0).unit(0.0625).point(-30000.5, 1.25).point(1.0/32768, 3)
	add("enhanced-f32", e.end(),
		"header 70000x3 scale 15 bits 32 rgbaf32",
		"color 1.5 -0.25 0.5 1",
		"draw_lines flat(0) 0.0625 (-30000.5 1.25)-(3.0517578e-05 3)",
	)

	// The specification's VarUInt examples, one to five bytes, as colour counts would be
	// too many: as a polygon's colour index, against a table that size is not; and a polygon
	// of 130 points, its count two bytes.
	v := newTvg(0, 8, 0, 1, 1, rgba8888(0x000000ff))
	v.command(1, 0).raw(0x81, 0x01).varUint(0)
	for i := range 130 {
		v.point(float64(i%100), 0)
	}
	add("varuint", v.end(),
		"header 1x1 scale 0 bits 8 rgba8888",
		"color 0 0 0 1",
		"fill_polygon flat(0) 130 points",
	)
	for _, ex := range []struct {
		value uint32
		bytes []byte
	}{
		{128, []byte{0x80, 0x01}},
		{16271, []byte{0x8F, 0x7F}},
		{16384, []byte{0x80, 0x80, 0x01}},
		{1048576, []byte{0x80, 0x80, 0x40}},
		{2147483648, []byte{0x80, 0x80, 0x80, 0x80, 0x08}},
		{4294967295, []byte{0xFF, 0xFF, 0xFF, 0xFF, 0x0F}},
	} {
		x := newTvg(0, 8, 0, 1, 1, rgba8888(0x000000ff))
		x.command(1, 0).count(3).raw(ex.bytes...).points(0, 0, 1, 0, 1, 1)
		add(fmt.Sprintf("varuint-%d", ex.value), x.end(), fmt.Sprintf("error: colour %d, past the table's 1", ex.value))
	}
	// Bytes after the end-of-document command are not the image's.
	tail := newTvg(0, 8, 0, 2, 2, nil)
	add("trailing", append(tail.end(), 0xde, 0xad), "header 2x2 scale 0 bits 8 rgba8888")

	// Refusals.
	refuse := func(name string, data []byte, why string) { add(name, data, "error: "+why) }
	refuse("short", []byte{0x72}, "too short")
	refuse("magic", []byte{0x72, 0x57, 1, 0, 0, 0, 0, 0}, "magic number is wrong")
	refuse("version", []byte{0x72, 0x56, 2, 0, 0, 0, 0, 0}, "version 2")
	refuse("custom-colors", []byte{0x72, 0x56, 1, 0x30, 1, 1, 0, 0}, "custom colour encoding")
	refuse("range-3", []byte{0x72, 0x56, 1, 0xC0, 1, 1, 0, 0}, "coordinate range 3")
	nf := newTvg(0, 8, 0, 4, 4, rgba8888(0xffffffff))
	nf.command(1, 0).count(3).varUint(0).points(0, 0, 1, 0)
	refuse("truncated", nf.bytes(), "ends at byte")
	noEnd := newTvg(0, 8, 0, 4, 4, nil)
	refuse("no-end", noEnd.bytes(), "before its end-of-document command")
	bad := newTvg(0, 8, 0, 4, 4, nil)
	bad.command(11, 0)
	refuse("command-11", bad.end(), "command 11")
	st := newTvg(0, 8, 0, 4, 4, rgba8888(0xffffffff))
	st.command(1, 3).count(3)
	refuse("style-3", st.end(), "style 3")
	ci := newTvg(0, 8, 0, 4, 4, rgba8888(0xffffffff))
	ci.command(1, 1).count(3).point(0, 0).point(1, 1).varUint(0).varUint(1)
	refuse("color-index", ci.end(), "colour 1, past the table's 1")
	two := newTvg(0, 8, 0, 4, 4, rgba8888(0xffffffff))
	two.command(1, 0).count(2).varUint(0).points(0, 0, 1, 1)
	refuse("two-point-polygon", two.end(), "a polygon of 2 points")
	pad := newTvg(0, 8, 0, 4, 4, rgba8888(0xffffffff))
	pad.command(3, 0).count(1).varUint(0).count(1).point(0, 0).raw(0x08).point(1, 1)
	refuse("tag-padding", pad.end(), "has padding bits set")
	af := newTvg(0, 8, 0, 4, 4, rgba8888(0xffffffff))
	af.command(3, 0).count(1).varUint(0).count(1).point(0, 0).tag(4, false).raw(0x04).unit(1).point(1, 1)
	refuse("arc-padding", af.end(), "arc flags 4 have padding bits set")
	long := newTvg(0, 8, 0, 4, 4, rgba8888(0xffffffff))
	long.command(1, 0).raw(0xFF, 0xFF, 0xFF, 0xFF, 0x1F)
	refuse("varuint-past-32-bits", long.end(), "a VarUInt past 32 bits")
	endStyle := newTvg(0, 8, 0, 4, 4, nil)
	refuse("end-with-style", append(endStyle.bytes(), 0x40), "end-of-document command has style 1")

	stdout := runTvgProgram(t, dir, tvgDescribe, files)
	got := strings.Split(strings.TrimSpace(stdout), "\n")
	compareTvgLines(t, got, want)
}

// std.tinyvg reads the text form, .tvgt (https://tinyvg.tech/download/text-format.txt),
// into the same value as the binary: each file here is the text twin of one built byte by
// byte in TestRun_TinyVgReadsEveryCommand — every command, style and path node, the three
// coordinate ranges and colour encodings — and prints exactly what the binary printed.
// Values are rounded as the binary stores them: a coordinate to the scale, a channel to its
// encoding. Malformed text is refused, each error naming its line.
func TestRun_TinyVgReadsTheTextForm(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()

	var files []string
	var want []string
	add := func(name, text string, lines ...string) {
		path := filepath.Join(dir, name+".tvgt")
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
		want = append(want, "== "+name)
		want = append(want, lines...)
	}

	add("every-command", `(tvg 1
  (40 30 1/4 u8888 default)
  ((1.000 0.000 0.000) (0 1 0 0.5019608))
  (
    (fill_polygon (flat 1) ((1 2) (3.25 -4) (5.5 6)))
    (fill_rectangles (linear (0 0) (10 0) 0 1) ((1 2 3 4) (5 6 7 8)))
    (fill_path (radial (5 5) (5 0) 1 0)
      ((1 1) ((line - 2 2) (horiz 1.5 3))
       (4 4) ((close -))))
    (draw_lines (flat 0) 0.5 (((0 0) (1 1)) ((2 2) (3 3))))
    (draw_line_loop (flat 1) 1 ((0 0) (4 0) (4 4)))
    (draw_line_strip (flat 0) 0.25 ((0 0) (4 0)))
    (draw_line_path (flat 1) 2
      ((0 0)
       ((vert - -1.75)
        (bezier - (1 2) (3 4) (5 6))
        (arc_circle 0.75 10 true false (7 8))
        (arc_ellipse - 6 3 -30 false true (9 10))
        (quadratic_bezier - (11 12) (13 14)))))
    (outline_fill_polygon (flat 0) (linear (0 0) (1 0) 1 0) 1.25 ((0 0) (8 0) (8 8)))
    (outline_fill_rectangles (radial (0 0) (0 9) 1 0) (flat 1) 0.5 ((1 1 2 2)))
    (outline_fill_path (flat 1) (radial (3 3) (6 3) 0 1) 1 ((3 3) ((line - 6 6))))
  )
)
`,
		"header 40x30 scale 2 bits 16 rgba8888",
		"color 1 0 0 1",
		"color 0 1 0 0.5019608",
		"fill_polygon flat(1) (1 2) (3.25 -4) (5.5 6)",
		"fill_rectangles linear(0 0 - 10 0, 0 1) [1 2 3 4] [5 6 7 8]",
		"fill_path radial(5 5 - 5 0, 1 0) {1 1: line(2 2) horizontal(3)/1.5} {4 4: close}",
		"draw_lines flat(0) 0.5 (0 0)-(1 1) (2 2)-(3 3)",
		"draw_line_loop flat(1) 1 (0 0) (4 0) (4 4)",
		"draw_line_strip flat(0) 0.25 (0 0) (4 0)",
		"draw_line_path flat(1) 2 {0 0: vertical(-1.75) cubic(1 2, 3 4, 5 6) arc(large=true sweep=false 10 7 8)/0.75 ellipse(large=false sweep=true 6 3 -30 9 10) quadratic(11 12, 13 14)}",
		"outline_fill_polygon flat(0) linear(0 0 - 1 0, 1 0) 1.25 (0 0) (8 0) (8 8)",
		"outline_fill_rectangles radial(0 0 - 0 9, 1 0) flat(1) 0.5 [1 1 2 2]",
		"outline_fill_path flat(1) radial(3 3 - 6 3, 0 1) 1 {3 3: line(6 6)}",
	)
	// RGB 565's five-bit red rounded to sixteen 31sts; units of 8 bits at scale 1, a
	// coordinate rounded to the nearest half.
	add("reduced-565", `(tvg 1 (200 100 1 u565 reduced)
  ((1 0 0) (0 1 0) (0 0 1) (0.51 0 0))
  ((fill_polygon (flat 3) ((-128 127) (0.2 0) (-1 1)))))`,
		"header 200x100 scale 0 bits 8 rgb565",
		"color 1 0 0 1",
		"color 0 1 0 1",
		"color 0 0 1 1",
		"color 0.516129 0 0 1",
		"fill_polygon flat(3) (-128 127) (0 0) (-1 1)",
	)
	add("enhanced-f32", `(tvg 1 (70000 3 1/32768 f32 enhanced) ((1.5 -0.25 0.5))
  ((draw_lines (flat 0) 0.0625 (((-30000.5 1.25) (0.000030517578125 3))))))`,
		"header 70000x3 scale 15 bits 32 rgbaf32",
		"color 1.5 -0.25 0.5 1",
		"draw_lines flat(0) 0.0625 (-30000.5 1.25)-(3.0517578e-05 3)",
	)

	refuse := func(name, text, why string) { add(name, text, "error: "+why) }
	const head = "(tvg 1 (10 10 1 u8888 default) ((1 1 1))\n"
	refuse("not-text", "import std.io\n", "not TinyVG text: it does not start `(tvg`")
	refuse("not-tvg", "(svg 1 (10 10 1 u8888 default) () ())", "line 1: the image starts `(tvg 1`")
	refuse("version", "(tvg 2 (10 10 1 u8888 default) () ())", "TinyVG version 2")
	refuse("scale", "(tvg 1 (10 10 1/3 u8888 default) () ())", "a power of two")
	refuse("custom", "(tvg 1 (10 10 1 custom default) () ())", "custom colour encoding")
	refuse("range", "(tvg 1 (10 10 1 u8888 wide) () ())", "coordinate range `wide`")
	refuse("channel", "(tvg 1 (10 10 1 u8888 default)\n ((1 1.5 0)) ())", "line 2: a colour channel of 1.5")
	refuse("unclosed", head+"((fill_polygon (flat 0) ((0 0) (1 0) (1 1)))\n", "line 2: this `(` is never closed")
	refuse("stray-close", head+"())\n)", "line 3: something after")
	refuse("command", head+"(\n  (fill_circle (flat 0) ()))\n)", "line 3: `fill_circle` is not a command")
	refuse("parts", head+"((fill_polygon (flat 0))))", "fill_polygon takes 2 parts, not 1")
	refuse("color-index", head+"(\n(fill_polygon (flat 1) ((0 0) (1 0) (1 1)))))", "line 3: colour 1, past the table's 1")
	refuse("two-points", head+"((fill_polygon (flat 0) ((0 0) (1 0)))))", "a polygon of 2 points")
	refuse("past-range", "(tvg 1 (10 10 1 u8888 reduced) ((1 1 1))\n((fill_polygon (flat 0)\n((0 0) (128 0) (1 1)))))",
		"line 3: 128 is past what 8-bit units at this scale hold")
	refuse("flag", head+"((fill_path (flat 0) ((0 0) ((arc_circle - 1 yes false (1 1)))))))", "`yes` is not true or false")
	refuse("node", head+"((fill_path (flat 0) ((0 0) ((curve - 1 1))))))", "`curve` is not a path node")
	refuse("number", head+"((fill_polygon (flat 0) ((0 0) (one 0) (1 1)))))", "a coordinate is a number, not `one`")
	refuse("style", head+"((fill_polygon (solid 0) ((0 0) (1 0) (1 1)))))", "`solid` is not a style")

	stdout := runTvgProgram(t, dir, tvgDescribe, files)
	got := strings.Split(strings.TrimSpace(stdout), "\n")
	compareTvgLines(t, got, want)
}

// std.tinyvg draws each command where the specification says, read back from the pixels:
// a polygon and a path filled by the even-odd rule (a hole left), rectangles, lines with
// round ends at their width and a pixel wide when thinner, a loop closed and a strip not,
// a path's width changed partway, the outline commands' line over their fill, circle and
// ellipse arcs turning the way `sweep` says, taking the large part when asked, their axes
// rotated, Béziers, linear and radial gradients and blending in linear light, translucency,
// and a picture drawn larger than its units. Each sample is a pixel's RGBA, a few levels
// either way allowed where the value is an interpolation.
func TestRun_TinyVgDrawsEachCommand(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()

	const (
		red   = 0xff0000ff
		green = 0x00ff00ff
		blue  = 0x0000ffff
	)
	type sample struct {
		x, y int
		rgba uint32 // 0 for transparent, whatever the colour channels hold
	}
	var files []string
	var sizes []string
	var want [][]sample
	var names []string
	draw := func(name string, data []byte, width, height int, samples ...sample) {
		path := filepath.Join(dir, name+".tvg")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
		names = append(names, name)
		sizes = append(sizes, fmt.Sprintf("%d %d", width, height))
		want = append(want, samples)
	}
	clear := uint32(0)

	// A square with a square hole: one polygon per path segment, even-odd between them.
	p := newTvg(0, 8, 0, 20, 20, rgba8888(red))
	p.command(3, 0).count(2).varUint(0).
		count(4).count(4).
		point(2, 2).tag(1, false).unit(18).tag(2, false).unit(18).tag(1, false).unit(2).tag(6, false).
		point(7, 7).tag(1, false).unit(13).tag(2, false).unit(13).tag(1, false).unit(7).tag(6, false)
	draw("path-hole", p.end(), 20, 20,
		sample{3, 3, red}, sample{16, 16, red}, sample{5, 10, red},
		sample{10, 10, clear}, sample{8, 8, clear}, sample{1, 1, clear}, sample{18, 18, clear})

	// A polygon crossing itself, a star whose middle the even-odd rule leaves empty.
	s := newTvg(0, 8, 0, 20, 20, rgba8888(blue))
	s.command(1, 0).count(5).varUint(0).points(10, 0, 16, 19, 0, 7, 20, 7, 4, 19)
	draw("star", s.end(), 20, 20,
		sample{10, 3, blue}, sample{3, 7, blue}, sample{10, 11, clear}, sample{0, 19, clear})

	// Rectangles filled first to last; RGB 565 colours drawn opaque.
	rc := newTvg(0, 8, 1, 10, 10, rgb565(0x001f, 0xf800))
	rc.command(2, 0).count(2).varUint(0).rect(0, 0, 6, 6).rect(4, 4, 6, 6)
	rc.command(2, 0).count(1).varUint(1).rect(4, 4, 2, 2)
	draw("rectangles", rc.end(), 10, 10,
		sample{1, 1, red}, sample{8, 8, red}, sample{5, 5, blue}, sample{8, 1, clear})

	// A line two units wide with round ends, and one of width 0 still a pixel.
	ln := newTvg(1, 8, 0, 20, 20, rgba8888(red, blue))
	ln.command(4, 0).count(1).varUint(0).unit(2).point(2, 5.5).point(18, 5.5)
	ln.command(4, 0).count(1).varUint(1).unit(0).point(2, 15.5).point(18, 15.5)
	draw("lines", ln.end(), 20, 20,
		sample{10, 5, red}, sample{1, 5, red}, sample{18, 5, red}, sample{0, 5, clear},
		sample{10, 7, clear}, sample{10, 3, clear},
		sample{10, 15, blue}, sample{10, 14, clear}, sample{10, 16, clear})

	// The same three points as a loop, closed, and as a strip, not.
	// Points on pixels' middles, so a line a unit wide covers one pixel whole.
	tri := []float64{2.5, 2.5, 17.5, 2.5, 2.5, 17.5}
	lp := newTvg(1, 8, 0, 20, 20, rgba8888(green))
	lp.command(5, 0).count(3).varUint(0).unit(1).points(tri...)
	draw("loop", lp.end(), 20, 20, sample{9, 10, green}, sample{9, 2, green}, sample{2, 9, green}, sample{6, 6, clear})
	sp := newTvg(1, 8, 0, 20, 20, rgba8888(green))
	sp.command(6, 0).count(3).varUint(0).unit(1).points(tri...)
	draw("strip", sp.end(), 20, 20, sample{9, 10, green}, sample{9, 2, green}, sample{2, 9, clear}, sample{6, 6, clear})

	// A drawn path one unit wide, its second line six: the width changes partway along.
	lw := newTvg(1, 8, 0, 20, 12, rgba8888(red))
	lw.command(7, 0).count(1).varUint(0).unit(1).count(2).point(2, 5.5).tag(0, false).point(10, 5.5).tag(0, true).unit(6).point(18, 5.5)
	draw("path-width", lw.end(), 20, 12, sample{5, 5, red}, sample{5, 7, clear}, sample{14, 7, red}, sample{14, 3, red}, sample{14, 1, clear})

	// Filled and outlined: the outline's colour on the edge, the fill's inside.
	of := newTvg(0, 8, 0, 20, 20, rgba8888(red, blue))
	of.command(8, 0).outlineCount(4, 0).varUint(0).varUint(1).unit(2).points(3, 3, 17, 3, 17, 17, 3, 17)
	draw("outline-polygon", of.end(), 20, 20, sample{10, 10, red}, sample{10, 3, blue}, sample{3, 10, blue}, sample{0, 0, clear})
	// Rectangles each filled and outlined before the next: the second's fill hides the
	// first's outline where they overlap.
	orc := newTvg(0, 8, 0, 20, 20, rgba8888(red, blue))
	orc.command(9, 0).outlineCount(2, 0).varUint(0).varUint(1).unit(2).rect(2, 2, 10, 10).rect(6, 6, 10, 10)
	draw("outline-rectangles", orc.end(), 20, 20,
		sample{4, 4, red}, sample{11, 4, blue}, sample{11, 8, red}, sample{15, 15, blue}, sample{18, 18, clear})
	op := newTvg(0, 8, 0, 20, 20, rgba8888(red, blue))
	op.command(10, 0).outlineCount(1, 0).varUint(0).varUint(1).unit(2).
		count(3).point(3, 3).tag(0, false).point(17, 3).tag(0, false).point(17, 17).tag(6, false)
	draw("outline-path", op.end(), 20, 20, sample{14, 7, red}, sample{10, 3, blue}, sample{10, 10, blue}, sample{5, 14, clear})

	// Half a circle from (2,10) to (18,10): turning left (sweep) it bulges down the
	// screen, turning right up.
	half := func(sweep bool) []byte {
		h := newTvg(0, 8, 0, 20, 20, rgba8888(green))
		h.command(3, 0).count(1).varUint(0).count(2).point(2, 10).tag(4, false).flags(false, sweep).unit(8).point(18, 10).tag(6, false)
		return h.end()
	}
	draw("arc-left", half(true), 20, 20, sample{10, 14, green}, sample{10, 16, green}, sample{10, 6, clear})
	draw("arc-right", half(false), 20, 20, sample{10, 5, green}, sample{10, 3, green}, sample{10, 14, clear})
	// A quarter of the circle round (10,10) from its left to its top, the small part and
	// the large; a radius too small to reach is grown until it does.
	quarter := func(large bool, radius float64) []byte {
		h := newTvg(0, 8, 0, 20, 20, rgba8888(green))
		h.command(3, 0).count(1).varUint(0).count(2).point(2, 10).tag(4, false).flags(large, false).unit(radius).point(10, 2).tag(6, false)
		return h.end()
	}
	// Small, it is the sliver of the circle round (10,10); large, three-quarters of the one
	// round (2,2).
	draw("arc-small", quarter(false, 8), 20, 20, sample{4, 5, green}, sample{2, 2, clear}, sample{0, 5, clear}, sample{12, 12, clear})
	draw("arc-large", quarter(true, 8), 20, 20, sample{4, 4, green}, sample{2, 2, green}, sample{0, 5, green}, sample{12, 12, clear})
	draw("arc-grown", quarter(false, 1), 20, 20, sample{4, 4, green}, sample{7, 7, clear})

	// An ellipse eight by three turned a quarter: tall, not wide. Unturned, the same radii
	// cannot reach from (10,2) to (10,18) and grow into a circle filling the middle row.
	ellipse := func(rotation float64) []byte {
		h := newTvg(0, 8, 0, 20, 20, rgba8888(blue))
		h.command(3, 0).count(1).varUint(0).count(2).point(10, 2).
			tag(5, false).flags(false, true).unit(8).unit(3).unit(rotation).point(10, 18).
			tag(5, false).flags(false, true).unit(8).unit(3).unit(rotation).point(10, 2)
		return h.end()
	}
	draw("ellipse-turned", ellipse(90), 20, 20,
		sample{10, 10, blue}, sample{11, 4, blue}, sample{11, 7, blue}, sample{15, 10, clear}, sample{4, 10, clear})
	draw("ellipse-grown", ellipse(0), 20, 20, sample{10, 10, blue}, sample{15, 10, blue}, sample{4, 10, blue})

	// A cubic and a quadratic bulging down from a line across: the curve's middle is
	// three-quarters (cubic) and half (quadratic) of the way to the control points.
	bz := newTvg(0, 8, 0, 40, 20, rgba8888(red))
	bz.command(3, 0).count(2).varUint(0).count(2).count(2).
		point(0, 2).tag(3, false).point(0, 18).point(16, 18).point(16, 2).tag(6, false).
		point(20, 2).tag(7, false).point(28, 18).point(36, 2).tag(6, false)
	draw("beziers", bz.end(), 40, 20,
		sample{8, 12, red}, sample{8, 15, clear}, sample{28, 8, red}, sample{28, 11, clear}, sample{2, 14, clear})

	// A linear gradient, red to blue across the middle ten units and held either side:
	// halfway, both channels are half of each in linear light (186), not sRGB's 128.
	lg := newTvg(0, 8, 0, 20, 4, rgba8888(red, blue))
	lg.command(2, 1).count(1).point(5, 0).point(15, 0).varUint(0).varUint(1).rect(0, 0, 20, 4)
	draw("linear-gradient", lg.end(), 20, 4,
		sample{1, 1, red}, sample{18, 2, blue},
		sample{5, 1, mixLinear(red, blue, 0.05)}, sample{14, 1, mixLinear(red, blue, 0.95)}, sample{10, 2, mixLinear(red, blue, 0.55)})
	// A radial gradient from the middle, green to red at five units and beyond.
	rg := newTvg(1, 8, 0, 21, 21, rgba8888(green, red))
	rg.command(2, 2).count(1).point(10.5, 10.5).point(15.5, 10.5).varUint(0).varUint(1).rect(0, 0, 21, 21)
	draw("radial-gradient", rg.end(), 21, 21,
		sample{10, 10, green}, sample{0, 0, red}, sample{20, 10, red}, sample{10, 15, red}, sample{13, 10, mixLinear(green, red, 0.6)},
		sample{10, 11, mixLinear(green, red, 0.2)})

	// Half-transparent red over blue blends in linear light; over nothing it keeps its alpha.
	// An opaque grey comes out as it went in, through linear light and back.
	tr := newTvg(0, 8, 0, 10, 10, rgba8888(blue, 0xff000080, 0x808080ff))
	tr.command(2, 0).count(1).varUint(0).rect(0, 0, 5, 10)
	tr.command(2, 0).count(1).varUint(1).rect(0, 0, 10, 5)
	tr.command(2, 0).count(1).varUint(2).rect(6, 6, 4, 4)
	draw("translucent", tr.end(), 10, 10,
		sample{2, 2, 0xba00baff}, sample{7, 2, 0xff000080}, sample{2, 7, blue}, sample{5, 7, clear}, sample{8, 8, 0x808080ff})
	// An RGBA f32 table is scRGB, linear already: a half is sRGB's 186.
	fl := newTvg(0, 8, 2, 4, 4, rgbaF32(0.5, 0.5, 0.5, 1))
	fl.command(2, 0).count(1).varUint(0).rect(0, 0, 4, 4)
	draw("f32-linear", fl.end(), 4, 4, sample{1, 1, 0xbababaff})

	// The picture drawn twice its size: a unit is two pixels.
	sc := newTvg(0, 8, 0, 10, 10, rgba8888(red))
	sc.command(2, 0).count(1).varUint(0).rect(2, 2, 3, 3)
	draw("scaled", sc.end(), 20, 20, sample{4, 4, red}, sample{9, 9, red}, sample{3, 3, clear}, sample{10, 10, clear})

	var calls []string
	for i, f := range files {
		var coords []string
		for _, s := range want[i] {
			coords = append(coords, fmt.Sprintf("(%d, %d)", s.x, s.y))
		}
		calls = append(calls, fmt.Sprintf("  show(%q, %s, [%s])", f, strings.ReplaceAll(sizes[i], " ", ", "), strings.Join(coords, ", ")))
	}
	src := filepath.Join(dir, "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.io.{ read_bytes }
import std.tinyvg.{ parse_tinyvg }

let main = () -> void => {
`+strings.Join(calls, "\n")+`
}

let show = (path: string, width: i64, height: i64, at: [](i64, i64)) -> void => {
  match parse_tinyvg(read_bytes(path).unwrap_or([])) {
    Err(why) => println("error: ${why}"),
    Ok(tvg) => {
      let picture = tvg.render_at(width, height)
      var line = ""
      for (x, y) in at {
        let o = (y * picture.width + x) * 4
        line = "${line} ${picture.rgba[o]} ${picture.rgba[o + 1]} ${picture.rgba[o + 2]} ${picture.rgba[o + 3]}"
      }
      println(line.trim())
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
	for i, samples := range want {
		fields := strings.Fields(got[i])
		if len(fields) != len(samples)*4 {
			t.Errorf("%s: %q, want %d samples", names[i], got[i], len(samples))
			continue
		}
		for k, s := range samples {
			var px [4]int
			for c := range 4 {
				px[c], _ = strconv.Atoi(fields[k*4+c])
			}
			if !pixelIs(px, s.rgba) {
				t.Errorf("%s: pixel (%d,%d) is %d %d %d %d, want %08x", names[i], s.x, s.y, px[0], px[1], px[2], px[3], s.rgba)
			}
		}
	}
}

// mixLinear is a and b, opaque colours written 0xRRGGBBAA, mixed by t as the specification
// interpolates a gradient: each channel taken to linear light (power 2.2), mixed, and back.
func mixLinear(a, b uint32, t float64) uint32 {
	out := uint32(0xff)
	for c := range 3 {
		shift := 24 - 8*c
		ca := math.Pow(float64(a>>shift&0xff)/255, 2.2)
		cb := math.Pow(float64(b>>shift&0xff)/255, 2.2)
		v := math.Round(math.Pow(ca+(cb-ca)*t, 1/2.2) * 255)
		out |= uint32(v) << shift
	}
	return out
}

// examples/ui/tinyvg.lyra, the viewer, played headless: a .tvg dropped on the window is
// fitted to the canvas over a checkerboard where it is transparent, a drag pans it, the
// primary modifier with = and the wheel zooms, and ⌘0 fits it again and ⌘1 shows it at its
// own size; a .tvgt named on the command line opens as the binary does; a file that is not
// TinyVG opens nothing and says why. The image is 40 × 20 units, its left half red: fitted
// across the canvas's 720 units less a margin of 24 each side, a unit is 16.8.
func TestRun_UiTinyVgViewer(t *testing.T) {
	t.Parallel()
	skipWithoutText(t)
	if err := command(t, "pkg-config", "--exists", "sdl3").Run(); err != nil {
		t.Skip("no SDL3")
	}
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()
	bin := filepath.Join(dir, "viewer")
	if _, stderr, code := captureRunUnoptimized(t, "build", "-o", bin, filepath.Join(root, "examples", "ui", "tinyvg.lyra")); code != 0 {
		t.Fatalf("building exited %d\nstderr: %s", code, stderr)
	}
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	half := newTvg(0, 8, 0, 40, 20, rgba8888(0xff0000ff))
	half.command(2, 0).count(1).varUint(0).rect(0, 0, 20, 20)
	binary := write("half.tvg", half.end())
	text := write("half.tvgt", []byte("(tvg 1 (40 20 1 u8888 reduced) ((1 0 0))\n  ((fill_rectangles (flat 0) ((0 0 20 20)))))\n"))
	broken := write("broken.tvg", []byte{0x72, 0x56, 1})

	shot := 0
	play := func(script string, args ...string) (string, image.Image) {
		t.Helper()
		shot++
		out := filepath.Join(dir, fmt.Sprintf("frame%d.png", shot))
		cmd := command(t, bin, append([]string{"--script", script, "--png", out}, args...)...)
		cmd.Env = append(cmd.Env, "SDL_VIDEODRIVER=dummy", "SDL_RENDER_DRIVER=software")
		printed, err := cmd.CombinedOutput()
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 2 {
			t.Skipf("SDL could not open a dummy window here: %s", printed)
		} else if ok && exitErr.ExitCode() == 1 && strings.HasPrefix(string(printed), "no font") {
			t.Skipf("no font here: %s", printed)
		} else if err != nil {
			t.Fatalf("playing %q: %v\n%s", script, err, printed)
		}
		f, err := os.Open(out)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		frame, err := png.Decode(f)
		if err != nil {
			t.Fatalf("the frame is not a PNG: %v", err)
		}
		return strings.TrimSpace(string(printed)), frame
	}
	red := [3]int{255, 0, 0}
	// The red half's columns and rows in the frame: first and one past the last.
	redBox := func(frame image.Image) (left, top, right, bottom int) {
		left, top = -1, -1
		b := frame.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if near(rgbAt(frame, x, y), red, 2) {
					if left < 0 || x < left {
						left = x
					}
					if top < 0 {
						top = y
					}
					right = max(right, x+1)
					bottom = y + 1
				}
			}
		}
		return
	}
	status := func(got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("status:\n got %q\nwant %q", got, want)
		}
	}

	printed, frame := play("drop:" + binary)
	status(printed, "half.tvg — 40×20, 1 colour, 1 command — 1680% (fitted)")
	left, top, right, bottom := redBox(frame)
	if left < 0 {
		t.Fatal("nothing red in the frame")
	}
	if left < 23 || left > 25 || right-left < 335 || right-left > 337 || bottom-top < 335 || bottom-top > 337 {
		t.Errorf("the red half is %d..%d × %d..%d, want 336 square from x 24", left, right, top, bottom)
	}
	// The transparent half, beside it: the checkerboard's white and grey, and between them
	// where a square's edge falls inside a pixel — nothing of the image.
	y := (top + bottom) / 2
	white, grey := [3]int{0xFF, 0xFF, 0xFF}, [3]int{0xE2, 0xE4, 0xE8}
	seen := map[[3]int]bool{}
	for x := right + 2; x < right+330; x++ {
		c := rgbAt(frame, x, y)
		seen[c] = true
		for i := range c {
			if c[i] < grey[i]-1 || c[i] > white[i] {
				t.Errorf("the transparent half at %d,%d is %v, not the checkerboard", x, y, c)
				break
			}
		}
	}
	if !seen[white] || !seen[grey] {
		t.Errorf("the transparent half's row holds %v, not both of the checkerboard's colours", seen)
	}

	_, dragged := play("drop:" + binary + " down:360,300 move:410,300 up:410,300")
	if l, _, _, _ := redBox(dragged); l != left+50 {
		t.Errorf("dragged 50 units right, the red half starts at %d, not %d", l, left+50)
	}
	printed, _ = play("Primary+= Primary+=", text)
	status(printed, "half.tvgt — 40×20, 1 colour, 1 command — 2625%")
	printed, _ = play("move:360,300 Primary+scroll:1", text)
	status(printed, "half.tvgt — 40×20, 1 colour, 1 command — 1344%")
	printed, _ = play("Primary+= Primary+0", binary)
	status(printed, "half.tvg — 40×20, 1 colour, 1 command — 1680% (fitted)")
	printed, actual := play("Primary+1", binary)
	status(printed, "half.tvg — 40×20, 1 colour, 1 command — 100%")
	if l, tp, r, b := redBox(actual); r-l != 20 || b-tp != 20 {
		t.Errorf("at its own size the red half is %d × %d, not 20 × 20", r-l, b-tp)
	}
	printed, nothing := play("", broken)
	status(printed, "broken.tvg: not a TinyVG file: too short")
	if l, _, _, _ := redBox(nothing); l >= 0 {
		t.Error("a file that did not open drew something red")
	}
}

// pixelIs says whether px is want, RGBA packed high byte first: within three levels a
// channel, or transparent when want is 0.
func pixelIs(px [4]int, want uint32) bool {
	if want == 0 {
		return px[3] == 0
	}
	for c := range 4 {
		w := int(want >> (24 - 8*c) & 0xff)
		if px[c] < w-3 || px[c] > w+3 {
			return false
		}
	}
	return true
}

// runTvgProgram writes program as main.lyra in dir and runs it with a `show` call a file,
// returning what it printed.
func runTvgProgram(t *testing.T, dir, program string, files []string) string {
	t.Helper()
	var calls []string
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
		calls = append(calls, fmt.Sprintf("  show(%q, %q)", name, f))
	}
	src := filepath.Join(dir, "main.lyra")
	if err := os.WriteFile(src, []byte(strings.Replace(program, "CALLS", strings.Join(calls, "\n"), 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := captureRun(t, "run", src)
	if code != 0 {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}
	return stdout
}

// compareTvgLines compares the lines printed with those wanted; a wanted "error: why" is
// met by any error saying why.
func compareTvgLines(t *testing.T, got, want []string) {
	t.Helper()
	for i := 0; i < len(want) || i < len(got); i++ {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if why, isError := strings.CutPrefix(w, "error: "); isError {
			if !strings.HasPrefix(g, "error: ") || !strings.Contains(g, why) {
				t.Errorf("line %d: got %q, want an error saying %q", i+1, g, why)
			}
			continue
		}
		if g != w {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, g, w)
		}
	}
}

// tvgDescribe prints a TinyVG file's parsed value — a .tvgt read as text: the header, each colour, and each
// command with its style, width and geometry (a polygon of more than a dozen points as
// its count).
const tvgDescribe = `import std.io.{ read_bytes, read_file }
import std.tinyvg.{ parse_tinyvg, parse_tinyvg_text, Style, Point, Rect, Segment, Rgba8888, Rgb565, RgbaF32 }

let main = () -> void => {
CALLS
}

let show = (name: string, path: string) -> void => {
  println("== ${name}")
  let read = if path.ends_with(".tvgt") {
    parse_tinyvg_text(read_file(path).unwrap_or(""))
  } else {
    parse_tinyvg(read_bytes(path).unwrap_or([]))
  }
  match read {
    Err(why) => println("error: ${why}"),
    Ok(tvg) => {
      let h = tvg.header
      let encoding = match h.encoding {
        Rgba8888 => "rgba8888",
        Rgb565 => "rgb565",
        RgbaF32 => "rgbaf32",
      }
      println("header ${h.width}x${h.height} scale ${h.scale} bits ${h.unit_bits} ${encoding}")
      for c in tvg.colors { println("color ${c.r} ${c.g} ${c.b} ${c.a}") }
      for c in tvg.commands {
        println(match c {
          FillPolygon { fill, points } => "fill_polygon ${style(fill)} ${points_of(points)}",
          FillRectangles { fill, rects } => "fill_rectangles ${style(fill)} ${rects_of(rects)}",
          FillPath { fill, path } => "fill_path ${style(fill)} ${path_of(path)}",
          DrawLines { line, width, lines } =>
            "draw_lines ${style(line)} ${width} ${[l in lines | "${pt(l.start)}-${pt(l.end)}"].join(" ")}",
          DrawLineLoop { line, width, points } => "draw_line_loop ${style(line)} ${width} ${points_of(points)}",
          DrawLineStrip { line, width, points } => "draw_line_strip ${style(line)} ${width} ${points_of(points)}",
          DrawLinePath { line, width, path } => "draw_line_path ${style(line)} ${width} ${path_of(path)}",
          OutlineFillPolygon { fill, line, width, points } =>
            "outline_fill_polygon ${style(fill)} ${style(line)} ${width} ${points_of(points)}",
          OutlineFillRectangles { fill, line, width, rects } =>
            "outline_fill_rectangles ${style(fill)} ${style(line)} ${width} ${rects_of(rects)}",
          OutlineFillPath { fill, line, width, path } =>
            "outline_fill_path ${style(fill)} ${style(line)} ${width} ${path_of(path)}",
        })
      }
    },
  }
}

let style = pure (s: Style) -> string => match s {
  Flat(i) => "flat(${i})",
  Linear { from, to, from_color, to_color } => "linear(${xy(from)} - ${xy(to)}, ${from_color} ${to_color})",
  Radial { from, to, from_color, to_color } => "radial(${xy(from)} - ${xy(to)}, ${from_color} ${to_color})",
}

let xy = pure (p: Point) -> string => "${p.x} ${p.y}"

let pt = pure (p: Point) -> string => "(${xy(p)})"

let points_of = pure (points: []Point) -> string =>
  if points.len() > 12 { "${points.len()} points" } else { [p in points | pt(p)].join(" ") }

let rects_of = pure (rects: []Rect) -> string => [r in rects | "[${r.x} ${r.y} ${r.width} ${r.height}]"].join(" ")

let path_of = pure (path: []Segment) -> string => [s in path | segment(s)].join(" ")

let segment = pure (s: Segment) -> string => {
  var parts = [xy(s.start) ++ ":"]
  for ins in s.instructions {
    let step = match ins.step {
      LineTo(p) => "line(${xy(p)})",
      Horizontal(x) => "horizontal(${x})",
      Vertical(y) => "vertical(${y})",
      Cubic(a, b, p) => "cubic(${xy(a)}, ${xy(b)}, ${xy(p)})",
      ArcCircle { large, sweep, radius, to } => "arc(large=${large} sweep=${sweep} ${radius} ${xy(to)})",
      ArcEllipse { large, sweep, radius_x, radius_y, rotation, to } =>
        "ellipse(large=${large} sweep=${sweep} ${radius_x} ${radius_y} ${rotation} ${xy(to)})",
      Close => "close",
      Quadratic(a, p) => "quadratic(${xy(a)}, ${xy(p)})",
    }
    parts.push(match ins.width {
      Some(w) => "${step}/${w}",
      None => step,
    })
  }
  "{${parts.join(" ")}}"
}
`

// tvgWriter builds a TinyVG file a field at a time, its units at the header's scale and
// bits.
type tvgWriter struct {
	scale, bits int
	buf         []byte
}

// newTvg starts a file: the header (scale, unit bits, colour encoding 0–3, size) and the
// colour table, whose bytes colors already holds, its count by the encoding's size.
func newTvg(scale, bits, encoding, width, height int, colors []byte) *tvgWriter {
	w := &tvgWriter{scale: scale, bits: bits}
	rangeCode := map[int]byte{16: 0, 8: 1, 32: 2}[bits]
	w.buf = []byte{0x72, 0x56, 1, byte(scale) | byte(encoding)<<4 | rangeCode<<6}
	w.uint(uint64(width))
	w.uint(uint64(height))
	size := []int{4, 2, 16, 4}[encoding]
	w.varUint(uint32(len(colors) / size))
	w.buf = append(w.buf, colors...)
	return w
}

func (w *tvgWriter) bytes() []byte { return w.buf }

// end adds the end-of-document command and answers the file.
func (w *tvgWriter) end() []byte { return append(w.buf, 0) }

func (w *tvgWriter) raw(b ...byte) *tvgWriter {
	w.buf = append(w.buf, b...)
	return w
}

func (w *tvgWriter) command(index, style int) *tvgWriter { return w.raw(byte(index) | byte(style)<<6) }

// count writes n as the format writes most counts, one less than itself.
func (w *tvgWriter) count(n int) *tvgWriter { return w.varUint(uint32(n - 1)) }

// outlineCount writes an outline command's count, one less than itself in six bits, beside
// the line's style.
func (w *tvgWriter) outlineCount(n, lineStyle int) *tvgWriter {
	return w.raw(byte(n-1) | byte(lineStyle)<<6)
}

func (w *tvgWriter) varUint(v uint32) *tvgWriter {
	for v >= 0x80 {
		w.buf = append(w.buf, byte(v)|0x80)
		v >>= 7
	}
	return w.raw(byte(v))
}

// uint writes v little-endian in the unit's bits.
func (w *tvgWriter) uint(v uint64) {
	for i := 0; i < w.bits/8; i++ {
		w.buf = append(w.buf, byte(v>>(8*i)))
	}
}

func (w *tvgWriter) unit(v float64) *tvgWriter {
	w.uint(uint64(int64(math.Round(v * float64(int(1)<<w.scale)))))
	return w
}

func (w *tvgWriter) point(x, y float64) *tvgWriter { return w.unit(x).unit(y) }

func (w *tvgWriter) points(xy ...float64) *tvgWriter {
	for i := 0; i+1 < len(xy); i += 2 {
		w.point(xy[i], xy[i+1])
	}
	return w
}

func (w *tvgWriter) rect(x, y, width, height float64) *tvgWriter {
	return w.unit(x).unit(y).unit(width).unit(height)
}

// tag writes a path instruction's tag: its kind, and whether a line width follows.
func (w *tvgWriter) tag(kind int, hasWidth bool) *tvgWriter {
	b := byte(kind)
	if hasWidth {
		b |= 0x10
	}
	return w.raw(b)
}

func (w *tvgWriter) flags(large, sweep bool) *tvgWriter {
	var b byte
	if large {
		b |= 1
	}
	if sweep {
		b |= 2
	}
	return w.raw(b)
}

// rgba8888 is a colour table of colours written 0xRRGGBBAA.
func rgba8888(colors ...uint32) []byte {
	var b []byte
	for _, c := range colors {
		b = binary.BigEndian.AppendUint32(b, c)
	}
	return b
}

// rgb565 is a colour table of 16-bit colours, red in the low five bits.
func rgb565(colors ...uint16) []byte {
	var b []byte
	for _, c := range colors {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return b
}

// rgbaF32 is a colour table of one colour as four little-endian floats.
func rgbaF32(r, g, b, a float32) []byte {
	var out []byte
	for _, v := range []float32{r, g, b, a} {
		out = binary.LittleEndian.AppendUint32(out, math.Float32bits(v))
	}
	return out
}
