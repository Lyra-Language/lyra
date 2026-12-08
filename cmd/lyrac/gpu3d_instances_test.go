package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bindings.gpu3d draws one mesh as many instances in one draw: a quad drawn three times,
// placed left, middle and right by its instances' matrices and tinted red, green and blue by
// theirs — each colour where its instance was placed. A draw that is not instanced (an
// instance count of 0) is drawn once by its own matrix, and one whose instances reach past those
// the frame was given is not drawn at all. Skipped where SDL finds no window or GPU, as on CI.
func TestRun_Gpu3dDrawsInstances(t *testing.T) {
	t.Parallel()
	skipWithoutSDL3(t)
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()
	src := filepath.Join(dir, "main.lyra")
	if err := os.WriteFile(src, []byte(gpu3dInstancesProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "instances")
	if _, stderr, code := captureRunUnoptimized(t, "build", "-o", bin, src); code != 0 {
		t.Fatalf("building exited %d\nstderr: %s", code, stderr)
	}
	printed, err := command(t, bin).CombinedOutput()
	if strings.HasPrefix(string(printed), "skipped:") {
		t.Skip(strings.TrimSpace(string(printed)))
	}
	if err != nil {
		t.Fatalf("%v\n%s", err, printed)
	}
	want := "instances ok\nunplaced ok\npast the end ok\n"
	if string(printed) != want {
		t.Errorf("printed\n%s\nwant\n%s", printed, want)
	}
}

const gpu3dInstancesProgram = `module main

import bindings.gpu3d.{
  Gpu3d,
  create,
  destroy,
  mesh,
  camera,
  frame,
  keep_frames,
  read,
  DOUBLE_SIDED,
  UNITS,
  UNLIT
}
import bindings.sdl3.{
  init,
  quit,
  INIT_VIDEO,
  create_window,
  destroy_window,
  window_size,
  window_pixel_density,
  poll_event,
  delay,
  Window
}
import std.math.{ Vec3, Mat4, translation }

let main = () -> u8 => {
  if !init(INIT_VIDEO) {
    println("skipped: no video")
    return 0
  }
  let window = match create_window("instances", 300, 100, 0) {
    Some(w) => w,
    None => {
      quit()
      println("skipped: no window")
      return 0
    },
  }
  let g = match create(window) {
    Some(g) => g,
    None => {
      destroy_window(window)
      quit()
      println("skipped: no GPU")
      return 0
    },
  }
  keep_frames(g, true)
  let code = check(g, window)
  destroy(g)
  destroy_window(window)
  quit()
  code
}

let check = (g: Gpu3d, window: Window) -> u8 => {
  var vertices: []f32 = []
  let corners: [](f32, f32) = [(-1.0, -1.0), (1.0, -1.0), (1.0, 1.0), (-1.0, 1.0)]
  for (x, y) in corners {
    for v in [x, y, 0.0, 0.0, 0.0, 1.0, 0.0, 0.0, 0.0, 0.0, 1.0, 1.0, 1.0, 1.0] { vertices.push(v) }
    for _ in 0..<12 { vertices.push(0.0) }
  }
  let quad = match mesh(g, vertices, [0, 1, 2, 0, 2, 3]) {
    Some(id) => id,
    None => {
      println("no mesh")
      return 1
    },
  }
  var instances: []f32 = []
  let placed: [](f32, f32, f32, f32) = [
    (-2.5, 1.0, 0.0, 0.0),
    (0.0, 0.0, 1.0, 0.0),
    (2.5, 0.0, 0.0, 1.0)
  ]
  for (x, r, gr, b) in placed {
    for v in translation(Vec3 { x: x, y: 0.0, z: 0.0 }).m { instances.push(v) }
    for v in [r, gr, b, 1.0] { instances.push(v) }
  }
  var failures: u8 = 0
  match shot(g, window, draw(Mat4.identity()), ints(quad, 0, 3), instances) {
    Some((w, h, px)) => {
      let red = at(px, w, h, 0.33)
      let green = at(px, w, h, 0.5)
      let blue = at(px, w, h, 0.67)
      if is(red, 0) && is(green, 1) && is(blue, 2) && dark(at(px, w, h, 0.05)) {
        println("instances ok")
      } else {
        println("instances: left ${red}, middle ${green}, right ${blue}")
        failures += 1
      }
    },
    None => {
      println("instances: no frame")
      failures += 1
    },
  }
  let right = translation(Vec3 { x: 2.5, y: 0.0, z: 0.0 })
  match shot(g, window, draw(right), ints(quad, 0, 0), instances) {
    Some((w, h, px)) => {
      let c = at(px, w, h, 0.67)
      if !dark(c) && dark(at(px, w, h, 0.5)) {
        println("unplaced ok")
      } else {
        println("unplaced: right ${c}, middle ${at(px, w, h, 0.5)}")
        failures += 1
      }
    },
    None => {
      println("unplaced: no frame")
      failures += 1
    },
  }
  match shot(g, window, draw(Mat4.identity()), ints(quad, 2, 2), instances) {
    Some((w, h, px)) => {
      var lit = 0
      for p in px {
        if !dark(p) { lit += 1 }
      }
      if lit == 0 { println("past the end ok") } else {
        println("past the end: ${lit} pixels drawn")
        failures += 1
      }
    },
    None => {
      println("past the end: no frame")
      failures += 1
    },
  }
  failures
}

// One draw's floats: its matrix, the identity for its normals, and an unlit white material.
let draw = pure (model: Mat4) -> []f32 => {
  var out: []f32 = []
  for v in model.m { out.push(v) }
  for v in Mat4.identity().m { out.push(v) }
  for k in 0..<200 {
    out.push(if k < 4 { 1.0 } else if k == 55 { UNLIT } else { 0.0 })
  }
  out
}

// One draw's integers: the quad, no textures, both sides, and its instances.
let ints = pure (quad: i64, first: i64, count: i64) -> []i64 => {
  var out = [quad, -1, -1, -1, -1, -1, DOUBLE_SIDED, 0]
  for _ in 0..<UNITS { out.push(-1) }
  out.push(first)
  out.push(count)
  out
}

let shot = (
  g: Gpu3d,
  window: Window,
  floats: []f32,
  n: []i64,
  instances: []f32
) -> Maybe<(i64, i64, []u32)> => {
  let (ww, wh) = window_size(window)
  let d = window_pixel_density(window)
  let w = (f32(ww) * d).round()
  let h = (f32(wh) * d).round()
  let eye = Vec3 { x: 0.0, y: 0.0, z: 8.0 }
  let seen = camera(eye, Vec3.zero(), 0.6, w, h)
  var tries = 0
  while tries < 30 {
    if frame(g, [0.0, 0.0, 0.0, 1.0], seen, [], floats, n, [], instances) {
      return read(g, w * h * 4)
    }
    while poll_event().is_some() {}
    delay(10)
    tries += 1
  }
  None
}

// The pixel a fraction of the way across the frame's middle row.
let at = pure (px: []u32, w: i64, h: i64, across: f32) -> u32 =>
  px[(h / 2) * w + (f32(w) * across).round()]

// Whether the pixel is mostly channel c (0 red, 1 green, 2 blue).
let is = pure (p: u32, c: i64) -> bool => {
  let r = (p >> 16) & 0xFF
  let g = (p >> 8) & 0xFF
  let b = p & 0xFF
  match c {
    0 => r > 150 && g < 60 && b < 60,
    1 => g > 150 && r < 60 && b < 60,
    _ => b > 150 && r < 60 && g < 60,
  }
}

let dark = pure (p: u32) -> bool => (p & 0xFFFFFF) == 0
`
