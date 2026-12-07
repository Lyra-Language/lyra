package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// std.svg reads a document into its tree: each element it knows with its attributes
// parsed, and one it does not know kept by name, so the rest still reads. Path data is
// kept up to its first error, as SVG draws it (every command). resvg's
// shapes/rect/simple-case.svg (from tools/resvg-tests.sh) is the first real file; the others
// are written here, one rule each.
func TestRun_SvgBuildsTheTree(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()

	var docs []string
	var want []string
	add := func(name, doc string, tree ...string) {
		path := filepath.Join(dir, name+".svg")
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		docs = append(docs, path)
		want = append(want, "== "+name)
		want = append(want, tree...)
	}

	simple := filepath.Join(root, "cmd/lyrac/testdata/svg/resvg/tests/shapes/rect/simple-case.svg")
	if _, err := os.Stat(simple); err == nil {
		docs = append(docs, simple)
		want = append(want,
			"== simple-case",
			"svg id=svg1 x=- y=- width=- height=- viewBox=0 0 200 200 par=-",
			`  title "Simple case"`,
			"  path id=path1 fill=red stroke=- d=M 20 20 L 20 180 L 180 180 L 180 20",
			"  rect id=rect1 x=20 y=20 width=160 height=160 rx=- ry=- fill=green stroke=-",
			"  rect id=frame x=1 y=1 width=198 height=198 rx=- ry=- fill=none stroke=black",
		)
	} else {
		t.Log("resvg's tests are not fetched (tools/resvg-tests.sh); simple-case.svg skipped")
	}

	add("unknown", `<svg><desc>d</desc><g><rect width="1"/></g><circle id="c" r="5"/></svg>`,
		"svg id=- x=- y=- width=- height=- viewBox=- par=-",
		"  other desc",
		"  other g",
		"  circle id=c cx=- cy=- r=5 fill=- stroke=-",
	)
	add("lengths", `<svg width="50%" height="2.5cm" x="3px"><rect x="1e1" y="+2" width="10q" height="1em"/></svg>`,
		"svg id=- x=3px y=- width=50% height=2.5cm viewBox=- par=-",
		"  rect id=- x=10 y=2 width=- height=1em rx=- ry=- fill=- stroke=-",
	)
	add("paths", `<svg>
<path d="M10 20L30 40"/>
<path d="M 10,20 30,40"/>
<path d="M1-2-3-4"/>
<path d="M 0 0 H 10 Z"/>
<path d="M 0 0 H 10 V 10 h -5 v -5 z"/>
<path d="M 0 0 H 1 2,3 L 4 4"/>
<path d="M 0 0 Z 5"/>
<path d="M 0 0 Zm 1 1 z"/>
<path d="M 0 0 H"/>
<path d="M 0 0 V 1,"/>
<path d="M 0 0 C 1 2 3 4 5 6 7 8 9 10 11 12"/>
<path d="M0,0c1,2,3,4,5,6"/>
<path d="M 0 0 C 1 2 3 4 5"/>
<path d="M 0 0 C 1 2 3 4 5 6 7"/>
<path d="M 0 0 S 1 2 3 4 s 5 6 7 8"/>
<path d="M 0 0 Q 1 2 3 4 q 5 6 7 8 T 9 10 11 12 t 1 1"/>
<path d="M 0 0 A 5 5 0 1 0 10 10 a 5 5 30 0 1 -10 -10"/>
<path d="M 0 0 a 5 5 0 106 6"/>
<path d="M 0 0 A 5 5 0 1 0 1 1 5,5 0 0,1 2 2"/>
<path d="M 0 0 A 5 5 0 2 0 1 1"/>
<path d="M 0 0 L 10"/>
<path d="M 0 0 L 1 2 3"/>
<path d="M 0 0 1,,2"/>
<path d="M 0 0, L 1 1"/>
<path d="L 5 5"/>
<path d="m 1 1 l -1 -1"/>
<path/>
</svg>`,
		"svg id=- x=- y=- width=- height=- viewBox=- par=-",
		"  path id=- fill=- stroke=- d=M 10 20 L 30 40",
		"  path id=- fill=- stroke=- d=M 10 20 30 40",
		"  path id=- fill=- stroke=- d=M 1 -2 -3 -4",
		"  path id=- fill=- stroke=- d=M 0 0 H 10 Z",
		"  path id=- fill=- stroke=- d=M 0 0 H 10 V 10 h -5 v -5 Z",
		"  path id=- fill=- stroke=- d=M 0 0 H 1 H 2 H 3 L 4 4",
		"  path id=- fill=- stroke=- d=M 0 0 Z",
		"  path id=- fill=- stroke=- d=M 0 0 Z m 1 1 Z",
		"  path id=- fill=- stroke=- d=M 0 0",
		"  path id=- fill=- stroke=- d=M 0 0 V 1",
		"  path id=- fill=- stroke=- d=M 0 0 C 1 2 3 4 5 6 7 8 9 10 11 12",
		"  path id=- fill=- stroke=- d=M 0 0 c 1 2 3 4 5 6",
		"  path id=- fill=- stroke=- d=M 0 0",
		"  path id=- fill=- stroke=- d=M 0 0 C 1 2 3 4 5 6",
		"  path id=- fill=- stroke=- d=M 0 0 S 1 2 3 4 s 5 6 7 8",
		"  path id=- fill=- stroke=- d=M 0 0 Q 1 2 3 4 q 5 6 7 8 T 9 10 11 12 t 1 1",
		"  path id=- fill=- stroke=- d=M 0 0 A 5 5 0 1 0 10 10 a 5 5 30 0 1 -10 -10",
		"  path id=- fill=- stroke=- d=M 0 0 a 5 5 0 1 0 6 6",
		"  path id=- fill=- stroke=- d=M 0 0 A 5 5 0 1 0 1 1 A 5 5 0 0 1 2 2",
		"  path id=- fill=- stroke=- d=M 0 0",
		"  path id=- fill=- stroke=- d=M 0 0",
		"  path id=- fill=- stroke=- d=M 0 0 L 1 2",
		"  path id=- fill=- stroke=- d=M 0 0",
		"  path id=- fill=- stroke=- d=M 0 0",
		"  path id=- fill=- stroke=- d=",
		"  path id=- fill=- stroke=- d=m 1 1 l -1 -1",
		"  path id=- fill=- stroke=- d=-",
	)
	add("aspect", `<svg><svg preserveAspectRatio="  xMinYMax
  slice "/><svg preserveAspectRatio="defer xMidYMid"/><svg preserveAspectRatio="xMidYMid bogus"/><svg preserveAspectRatio="none meet extra"/></svg>`,
		"svg id=- x=- y=- width=- height=- viewBox=- par=-",
		"  svg id=- x=- y=- width=- height=- viewBox=- par=xMinYMax slice",
		"  svg id=- x=- y=- width=- height=- viewBox=- par=xMidYMid",
		"  svg id=- x=- y=- width=- height=- viewBox=- par=-",
		"  svg id=- x=- y=- width=- height=- viewBox=- par=-",
	)
	add("viewbox", `<svg viewBox="0,0 , 10 -5"><svg viewBox="1 2 3"/><svg viewBox=".5.5 1e1 2"/></svg>`,
		"svg id=- x=- y=- width=- height=- viewBox=- par=-",
		"  svg id=- x=- y=- width=- height=- viewBox=- par=-",
		"  svg id=- x=- y=- width=- height=- viewBox=0.5 0.5 10 2 par=-",
	)
	add("not-svg", `<html/>`, "error: The root element is <html>, not <svg>.")
	add("not-xml", `<svg>`, "error: line 1: <svg> is never closed")

	var calls []string
	for _, f := range docs {
		name := strings.TrimSuffix(filepath.Base(f), ".svg")
		calls = append(calls, `  show("`+name+`", "`+f+`")`)
	}
	src := filepath.Join(dir, "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.svg.{ parse_svg_file, SvgElement, Svg, Title, Rect, Circle, Path, Other }
import std.svg.{ CssLengthPercentage, CssLPLength, CssLPPercentage, CssLength }
import std.svg.{ Num, Px, Cm, Mm, In, Pt, Em, Rem, Ex, Pc, CssColor, ViewBox }
import std.svg.{ PreserveAspectRatio, AspectRatioAlign, MeetOrSlice, Meet, Slice }
import std.svg.{ AlignNone, XMinYMin, XMidYMin, XMaxYMin, XMinYMid, XMidYMid, XMaxYMid }
import std.svg.{ XMinYMax, XMidYMax, XMaxYMax }
import std.svg.{ PathData, PathSegment, MoveToAbs, MoveToRel, LineToAbs, LineToRel, CoordinatePair }
import std.svg.{ LineToHorizAbs, LineToHorizRel, LineToVertAbs, LineToVertRel, ClosePath }
import std.svg.{ CubicBezierAbs, CubicBezierRel, SmoothCubicBezierAbs, SmoothCubicBezierRel }
import std.svg.{ QuadBezierAbs, QuadBezierRel, SmoothQuadBezierAbs, SmoothQuadBezierRel }
import std.svg.{ EllipticalArcCurveAbs, EllipticalArcCurveRel }

let main = () -> void => {
`+strings.Join(calls, "\n")+`
}

let show = (name: string, path: string) -> void => {
  println("== ${name}")
  match parse_svg_file(path) {
    Err(why) => println("error: ${why}"),
    Ok(e) => print_tree(e, ""),
  }
}

let print_tree = (e: SvgElement, indent: string) -> void => match e {
  Svg { id: id, x: x, y: y, width: w, height: h, viewBox: vb, preserveAspectRatio: par, children: cs } => {
    println("${indent}svg id=${text(id)} x=${length(x)} y=${length(y)} width=${length(w)} height=${length(h)} viewBox=${view_box(vb)} par=${aspect(par)}")
    for c in cs { print_tree(c, indent ++ "  ") }
  },
  Title { text: t } => println("${indent}title \"${text(t)}\""),
  Rect { id: id, x: x, y: y, width: w, height: h, rx: rx, ry: ry, fill: f, stroke: s } =>
    println("${indent}rect id=${text(id)} x=${length(x)} y=${length(y)} width=${length(w)} height=${length(h)} rx=${length(rx)} ry=${length(ry)} fill=${color(f)} stroke=${color(s)}"),
  Circle { id: id, cx: cx, cy: cy, r: r, fill: f, stroke: s } =>
    println("${indent}circle id=${text(id)} cx=${length(cx)} cy=${length(cy)} r=${length(r)} fill=${color(f)} stroke=${color(s)}"),
  Path { id: id, d: d, fill: f, stroke: s } =>
    println("${indent}path id=${text(id)} fill=${color(f)} stroke=${color(s)} d=${path_data(d)}"),
  Other(name) => println("${indent}other ${name}"),
}

let text = pure (m: Maybe<string>) -> string => m.unwrap_or("-")

let color = pure (m: Maybe<CssColor>) -> string => match m {
  Some(c) => base(c),
  None => "-",
}

let length = pure (m: Maybe<CssLengthPercentage>) -> string => match m {
  Some(CssLPPercentage(p)) => "${base(p)}%",
  Some(CssLPLength(l)) => match l {
    Num(n) => "${base(n)}",
    Px(n) => "${n}px",
    Cm(n) => "${n}cm",
    Mm(n) => "${n}mm",
    In(n) => "${n}in",
    Pt(n) => "${n}pt",
    Em(n) => "${n}em",
    Rem(n) => "${n}rem",
    Ex(n) => "${n}ex",
    Pc(n) => "${n}pc",
  },
  None => "-",
}

let view_box = pure (m: Maybe<ViewBox>) -> string => match m {
  Some(v) => "${v.min_x} ${v.min_y} ${v.width} ${v.height}",
  None => "-",
}

let aspect = pure (p: PreserveAspectRatio) -> string => {
  let (align, meet_or_slice) = p
  let a = match align {
    Some(AlignNone) => "none",
    Some(XMinYMin) => "xMinYMin",
    Some(XMidYMin) => "xMidYMin",
    Some(XMaxYMin) => "xMaxYMin",
    Some(XMinYMid) => "xMinYMid",
    Some(XMidYMid) => "xMidYMid",
    Some(XMaxYMid) => "xMaxYMid",
    Some(XMinYMax) => "xMinYMax",
    Some(XMidYMax) => "xMidYMax",
    Some(XMaxYMax) => "xMaxYMax",
    None => "-",
  }
  match meet_or_slice {
    Some(Meet) => "${a} meet",
    Some(Slice) => "${a} slice",
    None => a,
  }
}

let path_data = pure (m: Maybe<PathData>) -> string => {
  let Some(d) = m else { return "-" }
  var words: []string = []
  for s in base(d) {
    match s {
      MoveToAbs(ps) => words.push("M ${pairs(ps)}"),
      MoveToRel(ps) => words.push("m ${pairs(ps)}"),
      LineToAbs(ps) => words.push("L ${pairs(ps)}"),
      LineToRel(ps) => words.push("l ${pairs(ps)}"),
      LineToHorizAbs { x } => words.push("H ${x}"),
      LineToHorizRel { dx } => words.push("h ${dx}"),
      LineToVertAbs { y } => words.push("V ${y}"),
      LineToVertRel { dy } => words.push("v ${dy}"),
      ClosePath => words.push("Z"),
      CubicBezierAbs { triplets } => words.push("C " ++ [t in triplets | "${t.x1} ${t.y1} ${t.x2} ${t.y2} ${t.x} ${t.y}"].join(" ")),
      CubicBezierRel { triplets } => words.push("c " ++ [t in triplets | "${t.dx1} ${t.dy1} ${t.dx2} ${t.dy2} ${t.dx} ${t.dy}"].join(" ")),
      SmoothCubicBezierAbs { pairs: ps } => words.push("S " ++ [t in ps | "${t.x2} ${t.y2} ${t.x} ${t.y}"].join(" ")),
      SmoothCubicBezierRel { pairs: ps } => words.push("s " ++ [t in ps | "${t.dx2} ${t.dy2} ${t.dx} ${t.dy}"].join(" ")),
      QuadBezierAbs { triplets } => words.push("Q " ++ [t in triplets | "${t.x1} ${t.y1} ${t.x} ${t.y}"].join(" ")),
      QuadBezierRel { triplets } => words.push("q " ++ [t in triplets | "${t.dx1} ${t.dy1} ${t.dx} ${t.dy}"].join(" ")),
      SmoothQuadBezierAbs { points } => words.push("T ${pairs(points)}"),
      SmoothQuadBezierRel { points } => words.push("t ${pairs(points)}"),
      EllipticalArcCurveAbs { rx, ry, angle, largeArcFlag, sweepFlag, x, y } =>
        words.push("A ${rx} ${ry} ${angle} ${flag(largeArcFlag)} ${flag(sweepFlag)} ${x} ${y}"),
      EllipticalArcCurveRel { rx, ry, angle, largeArcFlag, sweepFlag, dx, dy } =>
        words.push("a ${rx} ${ry} ${angle} ${flag(largeArcFlag)} ${flag(sweepFlag)} ${dx} ${dy}"),
    }
  }
  words.join(" ")
}

let flag = pure (f: bool) -> string => if f { "1" } else { "0" }

let pairs = pure (ps: []CoordinatePair) -> string =>
  [p in ps | "${p.0} ${p.1}"].join(" ")
`), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := captureRun(t, "run", src)
	if code != 0 {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}
	got := strings.Split(strings.TrimSpace(stdout), "\n")
	for i := 0; i < len(want) || i < len(got); i++ {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			t.Errorf("line %d:\n got  %q\n want %q", i+1, g, w)
		}
	}
}

// std.svg draws a document into pixels. The first document is one rect, filled and stroked,
// placed so that every pixel is wholly inside a shape or wholly outside it — so its image is
// known exactly, with no reference renderer and no tolerance. The stroke is centred on the
// rect's edge: a width of 2 on x=2..8 covers 1..3 and 7..9 on each axis, over the fill.
//
// `.` is transparent, `#` opaque black, `G` opaque green (#008000); any other pixel prints
// as `?` and is listed after the grid. The image is written beside the test as a PNG, named
// in a failure, to look at.
func TestRun_SvgRendersAFilledAndStrokedRect(t *testing.T) {
	t.Parallel()
	// The renderer is not built: `render_svg` and `Canvas` are std/svg/render.lyra's sketch,
	// private. This is its first target; todo.md § SVG, "[OPEN] A CPU renderer".
	t.Skip("std.svg has no renderer yet (todo.md § SVG)")
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()

	doc := filepath.Join(dir, "rect.svg")
	if err := os.WriteFile(doc, []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10">
  <rect x="2" y="2" width="6" height="6" fill="green" stroke="black" stroke-width="2"/>
</svg>
`), 0o644); err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(dir, "rect.png")
	want := []string{
		"..........",
		".########.",
		".########.",
		".##GGGG##.",
		".##GGGG##.",
		".##GGGG##.",
		".##GGGG##.",
		".########.",
		".########.",
		"..........",
	}

	src := filepath.Join(dir, "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.io.{ read_file, write_bytes }
import std.png.{ write_png }
import std.svg.{ render_svg, Canvas }

let main = () -> void => {
  let Some(source) = read_file("`+doc+`") else {
    println("error: the document could not be read")
    return
  }
  match render_svg(source) {
    Err(why) => println("error: ${why}"),
    Ok(canvas) => {
      show(canvas)
      if let Ok(bytes) = write_png(canvas.width, canvas.height, canvas.rgba) {
        let _ = write_bytes("`+image+`", bytes)
      }
    },
  }
}

/// The canvas a row a line, then each pixel the grid could not name.
let show = (canvas: Canvas) -> void => {
  println("${canvas.width}x${canvas.height}")
  var odd: []string = []
  for y in 0..<canvas.height {
    var row = ""
    for x in 0..<canvas.width {
      let i = (y * canvas.width + x) * 4
      let (r, g, b, a) = (canvas.rgba[i], canvas.rgba[i + 1], canvas.rgba[i + 2], canvas.rgba[i + 3])
      let c = if a == 0 {
        "."
      } else if r == 0 && g == 0 && b == 0 && a == 255 {
        "#"
      } else if r == 0 && g == 128 && b == 0 && a == 255 {
        "G"
      } else {
        odd.push("(${x}, ${y}) is ${r} ${g} ${b} ${a}")
        "?"
      }
      row = row ++ c
    }
    println(row)
  }
  for o in odd { println(o) }
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := captureRun(t, "run", src)
	if code != 0 {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}
	got := strings.Split(strings.TrimSpace(stdout), "\n")
	want = append([]string{"10x10"}, want...)
	for i := 0; i < len(want) || i < len(got); i++ {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g != w {
			t.Errorf("line %d:\n got  %q\n want %q", i+1, g, w)
		}
	}
	if t.Failed() {
		t.Logf("the image drawn: %s", image)
	}
}
