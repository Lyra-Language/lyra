package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// std.game's pure modules are plain Lyra, so they run on the host: each case answers its own
// exit code. These are std.genesis's collision and entity tests case for case (collision_test.go,
// entity_test.go), in f32 pixels — the two runtimes are one design, and a game ported between
// them must find its collisions where it left them.

// std.genesis.collision's cases, in pixels: boxes, a box against an ellipse at its side and its
// curve, two ellipses, touching, mirroring, a map whose solid tile is its right half and, mirrored
// by its cell, its left; shapes with no area; colliders one-sided by layer.
func TestRun_GameCollisionShapesOverlap(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.collision
import std.game.collision.{ Shape, Collider }
import std.game.planes.{ FLIP_X }

let main = () -> u8 => {
  let box = Shape { x: 0.0, y: 0.0, width: 10.0, height: 10.0 }
  let disc = Shape { ellipse: true, x: 0.0, y: 0.0, width: 10.0, height: 10.0 }
  if !collision.overlaps(box, 0.0, 0.0, box, 9.0, 9.0) { return 1 }
  if collision.overlaps(box, 0.0, 0.0, box, 10.0, 0.0) { return 2 }
  if !collision.overlaps(box, 0.0, 0.0, disc, 9.0, 0.0) { return 3 }
  // The box's corner (10, 10) and the disc's centre (14, 14): 5.7 apart, past its 5.
  if collision.overlaps(box, 0.0, 0.0, disc, 9.0, 9.0) { return 4 }
  if !collision.overlaps(box, 0.0, 0.0, disc, 6.0, 6.0) { return 5 }
  if collision.overlaps(disc, 0.0, 0.0, disc, 8.0, 8.0) { return 6 }
  if !collision.overlaps(disc, 0.0, 0.0, disc, 6.0, 6.0) { return 7 }
  if collision.overlaps(disc, 0.0, 0.0, disc, 10.0, 0.0) { return 8 }
  if collision.mirrored(Shape { x: 2.0, y: 0.0, width: 3.0, height: 1.0 }, 10.0).x < 4.5 { return 9 }
  // A 3×2 map: tile 5 (the set's tile 1, whose shape is its right half) at (1, 0), and at
  // (1, 1) mirrored.
  let cells: [6]u32 = #[0, 5, 0, 0, FLIP_X | 5, 0]
  let starts: [3]u32 = #[0, 0, 1]
  let shapes: [1]Shape = #[Shape { x: 4.0, y: 0.0, width: 4.0, height: 8.0 }]
  let feet = Shape { x: 0.0, y: 0.0, width: 4.0, height: 4.0 }
  if collision.hits_map(feet, 8.0, 0.0, cells, 3, 4, starts, shapes) { return 10 }
  if !collision.hits_map(feet, 10.0, 0.0, cells, 3, 4, starts, shapes) { return 11 }
  if !collision.hits_map(feet, 8.0, 8.0, cells, 3, 4, starts, shapes) { return 12 }
  if collision.hits_map(feet, 12.0, 8.0, cells, 3, 4, starts, shapes) { return 13 }
  if collision.hits_map(feet, -20.0, -20.0, cells, 3, 4, starts, shapes) { return 14 }
  let none = Shape { x: 0.0, y: 0.0, width: 0.0, height: 0.0 }
  if none.overlaps(5.0, 5.0, box, 0.0, 0.0) { return 15 }
  if box.overlaps(0.0, 0.0, none, 5.0, 5.0) { return 16 }
  if none.hits_map(13.0, 2.0, cells, 3, 4, starts, shapes) { return 17 }
  let wall: u32 = 1
  let water: u32 = 2
  let player: u32 = 4
  let feet_c = Collider { shape: feet, layers: player, mask: wall }
  let star = Collider { shape: box, layers: 8, mask: player }
  if !star.meets(0.0, 0.0, feet_c, 2.0, 2.0) { return 18 }
  if feet_c.meets(2.0, 2.0, star, 0.0, 0.0) { return 19 }
  if star.meets(0.0, 0.0, feet_c, 20.0, 20.0) { return 20 }
  // The map's solid half-tile on the water layer: a hull looking for walls passes it.
  let tiles: [1]Collider = #[Collider { shape: shapes[0], layers: water, mask: 0 }]
  if feet_c.hits_map(10.0, 0.0, cells, 3, 4, starts, tiles) { return 21 }
  let swimmer = Collider { feet_c | mask: water }
  if !swimmer.hits_map(10.0, 0.0, cells, 3, 4, starts, tiles) { return 22 }
  if !swimmer.hits_map(8.0, 8.0, cells, 3, 4, starts, tiles) { return 23 }
  if swimmer.mirrored(10.0).shape.x < 5.5 { return 24 }
  // A fraction of a pixel is a place too: touching at 10 is clear, a hair past it is not.
  if collision.overlaps(box, 0.0, 0.0, box, 10.0, 0.0) || !collision.overlaps(box, 0.0, 0.0, box, 9.75, 0.0) { return 25 }
  0
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := captureRun(t, "run", src); code != 0 {
		t.Errorf("case %d failed; stderr: %s", code, stderr)
	}
}

// std.genesis.entity's cases, in pixels an update: speeding up and friction, gravity to
// MAX_FALL, walls on a layer its colliders look for and the map's edge, sliding, turning
// beside a wall, one-sided meeting, the diagonal no faster than the top speed, one-way
// colliders, banded map colliders, and open edges — plus a stick's lean, which the Genesis
// pad cannot give.
func TestRun_GameEntitiesMoveCollideAndMeet(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.collision.{ Shape, Collider }
import std.game.entity.{ Animation, EntityKind, MAX_FALL }
import std.game.ring.{ Ring, OnPlanet }

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0.0, y: 0.0, width: 0.0, height: 0.0 }, layers: 0, mask: 0 }
// Feet off the sprite's middle, as the hero's are: x 2..12 of 16, 4..14 mirrored.
const FEET: Collider = Collider { shape: Shape { x: 2.0, y: 12.0, width: 10.0, height: 4.0 }, layers: 4, mask: 1 }
const HERO: EntityKind = EntityKind {
  width: 16.0,
  height: 16.0,
  animation: STILL,
  colliders: #[FEET, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: 2.0,
  acceleration: 0.5,
  friction: 1.0,
  gravity: 0.0
}
const STAR: EntityKind = EntityKind {
  width: 8.0,
  height: 8.0,
  animation: STILL,
  colliders: #[Collider { shape: Shape { x: 0.0, y: 0.0, width: 8.0, height: 8.0 }, layers: 8, mask: 0 }, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: 0.0,
  acceleration: 0.0,
  friction: 0.0,
  gravity: 0.0
}

let near = pure (a: f32, b: f32) -> bool => (a - b).abs() < 0.001

let main = () -> u8 => {
  // Speeding up: 0.5 an update to 2, then held there; friction 1 an update to a stop.
  var e = HERO.spawn(10.0, 20.0)
  if !near(e.x(), 10.0) || !near(e.y(), 20.0) || !near(e.vx, 0.0) { return 1 }
  e.push(1.0, 0.0)
  if !near(e.vx, 0.5) { return 2 }
  for _ in 0..<10 { e.push(1.0, 0.0) }
  if !near(e.vx, 2.0) { return 3 }
  e.push(0.0, 0.0)
  e.push(0.0, 0.0)
  if !near(e.vx, 0.0) { return 4 }
  // Pushed both ways, each axis gains the acceleration over √2.
  e.push(-1.0, -1.0)
  if !near(e.vx, -0.353553) || !near(e.vy, -0.353553) { return 5 }
  e.move()
  if !near(e.x(), 9.646447) { return 6 }
  // Both ways at once: each axis's top speed over √2, so the diagonal is the top speed.
  var diagonal = HERO.spawn(0.0, 0.0)
  for _ in 0..<10 { diagonal.push(1.0, -1.0) }
  if !near(diagonal.vx, 1.414214) || !near(diagonal.vy, -1.414214) { return 18 }
  // One axis let go: the other goes on to the full top speed.
  for _ in 0..<10 { diagonal.push(1.0, 0.0) }
  if !near(diagonal.vx, 2.0) || !near(diagonal.vy, 0.0) { return 19 }
  // Gravity: the vertical axis falls, whatever is pushed, at most MAX_FALL.
  var falling = EntityKind { HERO | gravity: 2.0 }.spawn(0.0, 0.0)
  for _ in 0..<10 { falling.push(0.0, -1.0) }
  if !near(falling.vy, MAX_FALL) { return 7 }

  // A 4×4 map of 8-pixel cells: a wall (the set's tile 1, its collider on layer 1) at cell
  // (2, 1), so pixels x 16..24, y 8..16.
  let cells: [16]u32 = #[0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0]
  let starts: [3]u32 = #[0, 0, 1]
  let tiles: [1]Collider = #[Collider { shape: Shape { x: 0.0, y: 0.0, width: 8.0, height: 8.0 }, layers: 1, mask: 0 }]
  // Walking right into it, the feet (y 12..16) at the wall's rows: stopped with the feet
  // touching it, x speed gone.
  var w = HERO.spawn(0.0, 0.0)
  for _ in 0..<20 {
    w.push(1.0, 0.0)
    w.move_in(cells, 4, 1, starts, tiles)
  }
  if !near(w.x(), 4.0) || !near(w.vx, 0.0) { return 8 }
  // Pushed right and down along it: the x axis stays stopped, the y axis slides on.
  let before = w.y()
  for _ in 0..<4 {
    w.push(1.0, 1.0)
    w.move_in(cells, 4, 1, starts, tiles)
  }
  if !near(w.x(), 4.0) || w.y() <= before { return 9 }
  // The map's edge stops it as a wall does.
  var edge = HERO.spawn(0.0, 16.0)
  edge.push(-1.0, 0.0)
  edge.move_in(cells, 4, 1, starts, tiles)
  if !near(edge.x(), 0.0) || !near(edge.vx, 0.0) { return 10 }

  // Against the wall facing right (feet x 6..16), it turns left: mirrored, its feet would be
  // x 8..18, into the wall. They stay unturned, and walking down it gets past.
  var t = HERO.spawn(4.0, 0.0)
  t.mirrored = true
  for _ in 0..<30 {
    t.push(0.0, 1.0)
    t.move_in(cells, 4, 1, starts, tiles)
  }
  if t.y() < 10.0 { return 11 }
  if t.hit_mirrored != true { return 12 }

  // Meeting is one-sided: the star looks for nothing, the hero's feet look for layer 1 —
  // not the star's 8 — so neither meets the other until one looks for it.
  let star = STAR.spawn(4.0, 12.0)
  var hero = HERO.spawn(0.0, 0.0)
  if hero.meets(star) || star.meets(hero) { return 13 }
  var looking = EntityKind { HERO | colliders: #[Collider { FEET | mask: 8 }, NONE, NONE, NONE] }.spawn(0.0, 0.0)
  if !looking.meets(star) || star.meets(looking) { return 14 }
  // Facing the other way mirrors its colliders: feet x 4..14 still meet the star at 4..12.
  looking.mirrored = true
  if !looking.meets(star) { return 15 }
  // Both on a planet's map (640 round), they meet across its seam: the feet at x 634..644
  // reach the star at 2..10 past it — wrapped there, at 642..650 — and not off the planet.
  let round = Ring { x: 0.0, y: 0.0, radius: 200.0, columns: 80 }
  var seam_star = STAR.spawn(2.0, 12.0)
  var at_seam = EntityKind { HERO | colliders: #[Collider { FEET | mask: 8 }, NONE, NONE, NONE] }.spawn(632.0, 0.0)
  if at_seam.meets(seam_star) { return 49 }
  seam_star.grounding = OnPlanet(round)
  at_seam.grounding = OnPlanet(round)
  if !at_seam.meets(seam_star) { return 50 }

  // The map's own colliders (move_in_with): a box drawn on the map in its pixels, x 20..28,
  // on layer 1, stops the feet as a tile's would; one on layer 2 does not.
  let empty: [16]u32 = #[0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
  let one_band: [2]u32 = #[0, 1]
  let none_here: [1]Collider = #[NONE]
  let wall: [1]Collider = #[Collider { shape: Shape { x: 20.0, y: 0.0, width: 8.0, height: 32.0 }, layers: 1, mask: 0 }]
  var m = HERO.spawn(0.0, 0.0)
  for _ in 0..<20 {
    m.push(1.0, 0.0)
    m.move_in_with(empty, 4, 1, starts, tiles, one_band, wall)
  }
  if !near(m.x(), 8.0) || !near(m.vx, 0.0) { return 20 }
  let other: [1]Collider = #[Collider { shape: Shape { x: 20.0, y: 0.0, width: 8.0, height: 32.0 }, layers: 2, mask: 0 }]
  var past = HERO.spawn(0.0, 0.0)
  for _ in 0..<20 {
    past.push(1.0, 0.0)
    past.move_in_with(empty, 4, 1, starts, tiles, one_band, other)
  }
  if !near(past.x(), 16.0) { return 21 }
  if !FEET.hits_any(100.0, 0.0, #[Collider { shape: Shape { x: 0.0, y: 14.0, width: 300.0, height: 8.0 }, layers: 1, mask: 0 }]) { return 22 }

  // A one-way platform on the map, y 20..24 across it: falling, the feet land on it,
  // touching; jumping up from below into it passes; falling from inside it goes on
  // through; walking across a one-way wall passes.
  let platform: [1]Collider = #[Collider { shape: Shape { x: 0.0, y: 20.0, width: 32.0, height: 4.0 }, layers: 1, mask: 0, one_way: true }]
  let faller = EntityKind { HERO | gravity: 0.25 }
  var lands = faller.spawn(0.0, 0.0)
  for _ in 0..<60 {
    lands.push(0.0, 0.0)
    lands.move_in_with(empty, 4, 1, starts, tiles, one_band, platform)
  }
  if !near(lands.y(), 4.0) || !near(lands.vy, 0.0) { return 23 }
  var jumps = faller.spawn(0.0, 14.0)
  jumps.vy = -4.0
  jumps.move_in_with(empty, 4, 1, starts, tiles, one_band, platform)
  if !near(jumps.y(), 10.0) { return 24 }
  var drops = faller.spawn(0.0, 10.0)
  drops.vy = 1.0
  drops.move_in_with(empty, 4, 1, starts, tiles, one_band, platform)
  if !near(drops.y(), 11.0) { return 25 }
  let gate: [1]Collider = #[Collider { shape: Shape { x: 20.0, y: 15.0, width: 8.0, height: 17.0 }, layers: 1, mask: 0, one_way: true }]
  var walks = HERO.spawn(0.0, 0.0)
  for _ in 0..<20 {
    walks.push(1.0, 0.0)
    walks.move_in_with(empty, 4, 1, starts, tiles, one_band, gate)
  }
  if !near(walks.x(), 16.0) { return 26 }
  // A tile's collider one-way too, at cell (2, 2), pixels x 16..24, y 16..24: jumped up into
  // from below, then landed on from above.
  let low: [16]u32 = #[0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0]
  let ledge: [1]Collider = #[Collider { shape: Shape { x: 0.0, y: 0.0, width: 8.0, height: 8.0 }, layers: 1, mask: 0, one_way: true }]
  var under = faller.spawn(12.0, 14.0)
  under.vy = -4.0
  under.move_in(low, 4, 1, starts, ledge)
  if !near(under.y(), 10.0) { return 27 }
  var over = faller.spawn(12.0, 0.0)
  for _ in 0..<60 {
    over.push(0.0, 0.0)
    over.move_in(low, 4, 1, starts, ledge)
  }
  if !near(over.y(), 0.0) || !near(over.vy, 0.0) { return 28 }
  if !FEET.hits_any(0.0, 8.0, platform) || FEET.hits_any_moving(0.0, 8.0, 8.0, platform) { return 29 }

  // Banded: three 64-pixel bands. A post at x 140..148 is band 2's; a beam x 40..100
  // reaches bands 0 and 1, so it is in both. Only the bands a collider reaches are searched.
  let post = Collider { shape: Shape { x: 140.0, y: 0.0, width: 8.0, height: 32.0 }, layers: 1, mask: 0 }
  let beam = Collider { shape: Shape { x: 40.0, y: 12.0, width: 60.0, height: 4.0 }, layers: 1, mask: 0 }
  let bands: [4]u32 = #[0, 1, 2, 3]
  let banded: [3]Collider = #[beam, beam, post]
  if !FEET.hits_banded(132.0, 0.0, bands, banded) { return 30 }
  if FEET.hits_banded(100.0, 0.0, bands, banded) { return 31 }
  if !FEET.hits_banded(50.0, 0.0, bands, banded) || !FEET.hits_banded(60.0, 0.0, bands, banded) { return 32 }
  let only_post: [4]u32 = #[0, 0, 0, 1]
  let post_alone: [1]Collider = #[post]
  if !FEET.hits_banded(130.0, 0.0, only_post, post_alone) { return 33 }
  let edges: [3]u32 = #[0, 1, 2]
  let left_wall = Collider { shape: Shape { x: -20.0, y: 0.0, width: 24.0, height: 32.0 }, layers: 1, mask: 0 }
  let right_wall = Collider { shape: Shape { x: 120.0, y: 0.0, width: 40.0, height: 32.0 }, layers: 1, mask: 0 }
  let walls: [2]Collider = #[left_wall, right_wall]
  if !FEET.hits_banded(-6.0, 0.0, edges, walls) || !FEET.hits_banded(140.0, 0.0, edges, walls) { return 34 }
  let wide: [64]u32 = #[0; 64]
  var walker = HERO.spawn(100.0, 0.0)
  for _ in 0..<40 {
    walker.push(1.0, 0.0)
    walker.move_in_with(wide, 32, 1, starts, tiles, only_post, post_alone)
  }
  if !near(walker.x(), 128.0) || !near(walker.vx, 0.0) { return 35 }
  let second: [1]Collider = #[Collider { shape: Shape { x: 128.0, y: 0.0, width: 8.0, height: 32.0 }, layers: 1, mask: 0 }]
  if !FEET.hits_banded(118.0, 0.0, only_post, second) { return 36 }

  // Open edges (not kept in): the map's edges stop nothing.
  var drop = faller.spawn(0.0, 0.0)
  for _ in 0..<40 {
    drop.push(0.0, 0.0)
    drop.move_in_with(empty, 4, 1, starts, tiles, one_band, none_here, false)
  }
  if drop.y() <= 16.0 { return 37 }
  var out = HERO.spawn(0.0, 0.0)
  for _ in 0..<20 {
    out.push(1.0, 0.0)
    out.move_in_with(empty, 4, 1, starts, tiles, one_band, none_here, false)
  }
  if out.x() <= 16.0 || near(out.vx, 0.0) { return 38 }
  var kept = HERO.spawn(0.0, 0.0)
  for _ in 0..<20 {
    kept.push(1.0, 0.0)
    kept.move_in(empty, 4, 1, starts, tiles)
  }
  if !near(kept.x(), 16.0) { return 39 }
  var back = HERO.spawn(0.0, 0.0)
  for _ in 0..<20 {
    back.push(-1.0, 0.0)
    back.move_in(empty, 4, 1, starts, tiles, false)
  }
  if back.x() >= 0.0 { return 40 }
  var walled = HERO.spawn(0.0, 0.0)
  for _ in 0..<20 {
    walled.push(1.0, 0.0)
    walled.move_in_with(empty, 4, 1, starts, tiles, one_band, wall, false)
  }
  if !near(walled.x(), 8.0) { return 41 }

  // A stick's lean: half a push heads for half the top speed, and easing off from full
  // speed slows to it by friction.
  var stick = HERO.spawn(0.0, 0.0)
  for _ in 0..<10 { stick.push(0.5, 0.0) }
  if !near(stick.vx, 1.0) { return 42 }
  for _ in 0..<10 { stick.push(1.0, 0.0) }
  stick.push(0.5, 0.0)
  if !near(stick.vx, 1.0) { return 43 }

  // Grown about the middle: the hero's feet, 2..12 and 12..16 of 16, twice the size are -4..16
  // and 16..24, reaching a star at 15, 10 that they did not. Looking for its layer, as
  // looking above does.
  var big = HERO.spawn(0.0, 0.0)
  big.kind.colliders[0].mask = 8
  let star_beside = STAR.spawn(15.0, 10.0)
  if big.meets(star_beside) { return 44 }
  big.scale = 2.0
  if !big.meets(star_beside) { return 45 }
  // Turned, its colliders keep their shapes.
  big.angle = 90.0
  if !big.meets(star_beside) { return 46 }
  // Against the wall, its colliders wait to grow, as turning waits; clear of it, they grow.
  walled.scale = 2.0
  walled.move_in_with(empty, 4, 1, starts, tiles, one_band, wall, false)
  if !near(walled.hit_scale, 1.0) || !near(walled.x(), 8.0) { return 47 }
  for _ in 0..<10 {
    walled.push(-1.0, 0.0)
    walled.move_in_with(empty, 4, 1, starts, tiles, one_band, wall, false)
  }
  if !near(walled.hit_scale, 2.0) { return 48 }
  0
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := captureRun(t, "run", src); code != 0 {
		t.Errorf("case %d failed; stderr: %s", code, stderr)
	}
}

// Drawn between updates: a sprite slides from where it came from by the fraction given, and
// stays put without one; a plane scrolled this update slides from where the last left it, one
// not scrolled stays, and a map written anew slides from nowhere; an entity shown in two
// updates in a row trails its sprites, a glow beside it too, and put somewhere it does not.
func TestRun_GameDrawsBetweenUpdates(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.collision.{ Shape, Collider }
import std.game.entity.{ Animation, EntityKind }
import std.game.planes
import std.game.sprites
import std.game.sprites.{ Sprite }

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0.0, y: 0.0, width: 0.0, height: 0.0 }, layers: 0, mask: 0 }
const HERO: EntityKind = EntityKind {
  width: 16.0,
  height: 16.0,
  animation: STILL,
  colliders: #[NONE, NONE, NONE, NONE],
  collider_count: 0,
  max_speed: 2.0,
  acceleration: 0.5,
  friction: 1.0,
  gravity: 0.0
}
const CELLS: [4]u32 = #[0, 0, 0, 0]

let near = pure (a: f32, b: f32) -> bool => (a - b).abs() < 0.001

let piece = pure (x: f32, y: f32) -> Sprite =>
  Sprite { x: x, y: y, width: 16.0, height: 16.0, sheet_x: 0.0, sheet_y: 0.0 }

let main = () -> u8 => {
  // A sprite on its own is where it is; one that came from 4 left of it is halfway at 0.5.
  sprites.clear()
  sprites.add(piece(10.0, 20.0))
  let (x0, y0) = sprites.added()[0].at(0.5)
  if !near(x0, 10.0) || !near(y0, 20.0) { return 1 }
  sprites.came_from(0, -4.0, 0.0)
  let (x1, _) = sprites.added()[0].at(0.5)
  if !near(x1, 8.0) { return 2 }
  let (x2, _) = sprites.added()[0].at(1.0)
  if !near(x2, 10.0) { return 3 }

  // A map written anew: its first scroll slides from nowhere, nor do sprites that update.
  planes.write_plane(planes.PLANE_B, CELLS, 2)
  sprites.clear()
  planes.set_scroll(planes.PLANE_B, 0.0, 0.0)
  sprites.add(piece(10.0, 20.0))
  sprites.came_from(0, -4.0, 0.0)
  if sprites.added()[0].was_there { return 4 }
  // The next update scrolls it on: halfway, it is halfway; scrolled twice in an update, it
  // slides from where the last update left it.
  sprites.clear()
  planes.set_scroll(planes.PLANE_B, 5.0, 2.0)
  planes.set_scroll(planes.PLANE_B, 10.0, 4.0)
  let (px, py) = planes.plane(planes.PLANE_B).scrolled_at(0.5)
  if !near(px, 5.0) || !near(py, 2.0) { return 5 }
  // An update that does not scroll it leaves it where it is.
  sprites.clear()
  let (qx, _) = planes.plane(planes.PLANE_B).scrolled_at(0.5)
  if !near(qx, 10.0) { return 6 }

  // An entity shown in one update, then 4 right in the next: its sprites trail, and a glow
  // added after it trails with it.
  var hero = HERO.spawn(0.0, 0.0)
  sprites.clear()
  sprites.add(piece(10.0, 10.0))
  hero.shown_at(10.0, 10.0, 0)
  if sprites.added()[0].was_there { return 7 }
  sprites.clear()
  sprites.add(piece(14.0, 10.0))
  hero.shown_at(14.0, 10.0, 0)
  let (hx, _) = sprites.added()[0].at(0.5)
  if !near(hx, 12.0) { return 8 }
  sprites.add(piece(10.0, 6.0))
  hero.trail_sprites(1)
  let (gx, _) = sprites.added()[1].at(0.5)
  if !near(gx, 8.0) { return 9 }
  // Put somewhere, it is there at once.
  hero.place(100.0, 0.0)
  sprites.clear()
  sprites.add(piece(110.0, 10.0))
  hero.shown_at(110.0, 10.0, 0)
  if sprites.added()[0].was_there { return 10 }
  // Not shown for an update, it does not slide across the gap.
  sprites.clear()
  sprites.clear()
  sprites.add(piece(130.0, 10.0))
  hero.shown_at(130.0, 10.0, 0)
  if sprites.added()[0].was_there { return 11 }
  0
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := captureRun(t, "run", src); code != 0 {
		t.Errorf("case %d failed; stderr: %s", code, stderr)
	}
}

// std.game.camera: the view moves only when what it follows leaves the zone, by just enough,
// never past the world, at whole pixels; `sees` is the screen's edges; show_map and
// scroll_map write and scroll the plane.
func TestRun_GameCameraFollows(t *testing.T) {
	t.Parallel()
	skipWithoutSDL3(t)
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.camera.{ Camera }
import std.game.planes

let main = () -> u8 => {
  var view = Camera { world_width: 1000.0, world_height: 400.0, view_width: 300.0, view_height: 200.0 }
  view.zone = view.thirds()
  if view.zone.left < 99.5 || view.zone.right > 200.5 { return 1 }
  // Inside the zone: no move.
  view.follow(120.0, 80.0, 16.0, 16.0)
  if view.x > 0.5 || view.y > 0.5 { return 2 }
  // Past its right edge by 30.5: moved just enough, to a whole pixel.
  view.follow(214.5, 80.0, 16.0, 16.0)
  if view.x < 29.5 || view.x > 30.5 { return 3 }
  // Never past the world's edges.
  view.follow(990.0, 390.0, 16.0, 16.0)
  if view.x > 700.5 || view.x < 699.5 || view.y > 200.5 || view.y < 199.5 { return 4 }
  view.follow(0.0, 0.0, 16.0, 16.0)
  if view.x > 0.5 || view.y > 0.5 { return 5 }
  if view.sees(-16.0, 0.0, 16.0, 16.0) || !view.sees(-15.0, 0.0, 16.0, 16.0) || view.sees(300.0, 0.0, 8.0, 8.0) { return 6 }
  let cells: [4]u32 = #[1, 2, 3, 4]
  view.follow(500.0, 0.0, 16.0, 16.0)
  view.show_map(planes.PLANE_B, cells, 2)
  let shown = planes.plane(planes.PLANE_B)
  if shown.width != 2 || shown.cells.len() != 4 || shown.cells[3] != 4 { return 7 }
  if shown.x < 1.0 { return 8 }
  0
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := captureRun(t, "run", src); code != 0 {
		t.Errorf("case %d failed; stderr: %s", code, stderr)
	}
}

// A cutscene's camera (`pan_to`): a step of its speed on each axis towards a point, whether it
// is there — 25 steps to (100, 50) at 4, along the straight line, both axes arriving together —
// a step at most 4 on X and 2 on Y — the target held inside
// the world, and a world smaller than the view centred; `centred_on` the view with a rectangle
// in its middle.
func TestRun_GameCameraPans(t *testing.T) {
	t.Parallel()
	skipWithoutSDL3(t)
	setenv(t, "LYRA_STD", repoRoot(t))
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.camera.{ Camera }

let main = () -> u8 => {
  var view = Camera { world_width: 640.0, world_height: 384.0, view_width: 320.0, view_height: 224.0 }
  var steps = 0
  var bent = false
  loop {
    let (wx, wy) = (view.x, view.y)
    let there = view.pan_to(100.0, 50.0, 4.0)
    // Halfway along X, halfway along Y: a straight line.
    if view.x > 49.5 && view.x < 50.5 && (view.y < 24.5 || view.y > 25.5) { bent = true }
    if view.x - wx > 4.01 || view.y - wy > 2.01 { bent = true }
    if there { break }
    steps += 1
  }
  if bent || steps + 1 != 25 || view.x < 99.5 || view.x > 100.5 || view.y < 49.5 || view.y > 50.5 { return 1 }
  while !view.pan_to(1000.0, 1000.0, 8.0) {}
  if view.x < 319.5 || view.x > 320.5 || view.y < 159.5 || view.y > 160.5 { return 2 }
  let (cx, cy) = view.centred_on(200.0, 100.0, 16.0, 24.0)
  if cx < 47.5 || cx > 48.5 || cy < 0.0 - 0.5 || cy > 0.5 { return 3 }
  var small = Camera { world_width: 200.0, world_height: 100.0, view_width: 320.0, view_height: 224.0 }
  while !small.pan_to(50.0, 50.0, 2.0) {}
  if small.x < -60.5 || small.x > -59.5 || small.y < -62.5 || small.y > -61.5 { return 4 }
  0
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := captureRun(t, "run", src); code != 0 {
		t.Errorf("case %d failed; stderr: %s", code, stderr)
	}
}

// A screen filling the window by showing more (`Expand`) grows along the window's longer
// side, and a camera told the new size (`resize_view`) stays centred where it was, its zone
// moved by half the growth, never past the world — and a world smaller than the view is
// centred in it. At an art scale the screen's size is counted in the art's pixels. Played headless, the window is the screen's
// own size, so nothing grows: a smooth look draws the tiles exactly as a pixelated one at 1:1,
// each from its own pixels inside its gutter.
func TestRun_GameScreenExpandsAndLooksSmooth(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.screen
import std.game.screen.{ Expand, Smooth }
import std.game.camera.{ Camera }
import std.game.planes
import std.game.sprites

const CELLS: [2]u32 = #[1, 2]

let main = () -> u8 => {
  if screen.expanded(1920, 1080, 2560, 1080) != (2560, 1080) { return 1 }
  if screen.expanded(1920, 1080, 1920, 1440) != (1920, 1440) { return 2 }
  if screen.expanded(1920, 1080, 3840, 2160) != (1920, 1080) { return 3 }
  if screen.expanded(384, 216, 1000, 1000) != (384, 384) { return 4 }
  var view = Camera { x: 400.0, y: 0.0, world_width: 2000.0, world_height: 300.0, view_width: 300.0, view_height: 200.0 }
  view.zone = view.thirds()
  view.resize_view(400.0, 300.0)
  if view.x < 349.5 || view.x > 350.5 || view.y > 0.5 { return 5 }
  if view.zone.left < 149.5 || view.zone.left > 150.5 || view.zone.bottom < 182.5 || view.zone.bottom > 183.5 { return 6 }
  view.resize_view(2400.0, 300.0)
  if view.x > -199.5 || view.x < -200.5 { return 7 }
  // A world smaller than the view is centred in it, from the start and as it follows.
  let small = Camera { world_width: 100.0, world_height: 50.0, view_width: 300.0, view_height: 200.0 }.kept_inside()
  if small.x > -99.5 || small.x < -100.5 || small.y > -74.5 || small.y < -75.5 { return 10 }
  var follows = small
  follows.follow(10.0, 10.0, 8.0, 8.0)
  if follows.x > -99.5 || follows.x < -100.5 { return 11 }

  if !screen.open("smooth", 32, 16) { return 8 }
  screen.set_fit(Expand)
  screen.set_look(Smooth)
  if screen.width() != 32 || screen.height() != 16 { return 9 }
  // The art at 2: the screen shows half as many of its pixels each way.
  screen.set_art_scale(2)
  if screen.width() != 16 || screen.height() != 8 { return 12 }
  screen.set_art_scale(1)
  var tiles: [768]u32 = #[0; 768]
  for row in 0..<16 {
    for column in 0..<16 {
      tiles[row * 48 + 16 + column] = 0xFF00FF00
      tiles[row * 48 + 32 + column] = if column < 8 { 0xFF000000 } else { 0xFFFFFFFF }
    }
  }
  screen.load_tiles(3, tiles, 0, 16)
  planes.write_plane(planes.PLANE_B, CELLS, 2)
  while screen.running() {
    sprites.clear()
    screen.show()
  }
  screen.close()
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	frame := playGame(t, src, "--frames", "1")
	green, white, black := [3]byte{0, 255, 0}, [3]byte{255, 255, 255}, [3]byte{0, 0, 0}
	for _, c := range []struct {
		x, y int
		want [3]byte
		what string
	}{
		{0, 0, green, "tile 1's first pixel"},
		{15, 15, green, "tile 1's last, beside tile 2's black"},
		{16, 0, black, "tile 2's first, beside tile 1's green"},
		{31, 15, white, "tile 2's last"},
	} {
		if got := frame.at(c.x, c.y); got != c.want {
			t.Errorf("%s: (%d, %d) is %v, want %v", c.what, c.x, c.y, got, c.want)
		}
	}
}

// examples/game/walker.lyra played as Vega's checks play a game: headless (SDL's dummy
// driver, the software renderer), 30 frames holding right, the last written as a PPM. The
// backdrop shows in the field's border, grass in plane B, and the hero — the screen's
// middle, x 152 — has walked 60 pixels: 2 an update, one update a frame under --frames.
func TestRun_GameWalkerPlaysItself(t *testing.T) {
	t.Parallel()
	frame := playGame(t, filepath.Join(repoRoot(t), "examples", "game", "walker.lyra"),
		"--frames", "30", "--hold", "right")
	if frame.w != 320 || frame.h != 224 {
		t.Fatalf("the frame is %dx%d, want 320x224 (the screen at scale 1)", frame.w, frame.h)
	}
	for _, c := range []struct {
		x, y int
		want [3]byte
		what string
	}{
		{2, 2, [3]byte{32, 64, 160}, "the backdrop, in the border"},
		{212 + 5, 104 + 4, [3]byte{0xE0, 0x30, 0x20}, "the hero, 60 pixels right of the middle"},
		{212 + 9, 104 + 5, [3]byte{0xFF, 0xFF, 0xFF}, "the hero's eye"},
	} {
		if got := frame.at(c.x, c.y); got != c.want {
			t.Errorf("%s: (%d, %d) is %v, want %v", c.what, c.x, c.y, got, c.want)
		}
	}
	if got := frame.at(152+5, 104+4); got == [3]byte{0xE0, 0x30, 0x20} {
		t.Errorf("the hero is still in the middle: he did not walk")
	}
}

// examples/game/planet.lyra played headless, 300 frames holding right: he walks round the
// planet, drops down the cave's first shaft and along it — the camera on him and turned so the
// cave's floor is below him and its roof, under the grass, above.
func TestRun_GamePlanetPlaysItself(t *testing.T) {
	t.Parallel()
	frame := playGame(t, filepath.Join(repoRoot(t), "examples", "game", "planet.lyra"),
		"--frames", "300", "--hold", "right")
	red, brown, grass, space := [3]byte{0xE0, 0x30, 0x20}, [3]byte{0x8A, 0x5A, 0x30}, [3]byte{0x38, 0xB0, 0x40}, [3]byte{8, 8, 24}
	for _, c := range []struct {
		x, y int
		want [3]byte
		what string
	}{
		{160, 112, red, "the hero, in the middle"},
		{160, 130, brown, "the cave's floor, below him"},
		{160, 100, space, "the cave, above him"},
		{160, 80, brown, "its roof"},
		{160, 72, grass, "the grass on it"},
		{160, 64, space, "the sky over the planet"},
	} {
		if got := frame.at(c.x, c.y); got != c.want {
			t.Errorf("%s: (%d, %d) is %v, want %v", c.what, c.x, c.y, got, c.want)
		}
	}
}

// std.game.screen composes a frame in the Genesis's order: plane B, plane A, the sprites,
// then the planes' front cells, then the front sprites. A sprite covers a cell behind it; a
// front cell covers the sprite; a front sprite covers the front cell. A cell's FLIP_X
// mirrors its tile, and its palette picks which art its tile is drawn from. Four 8×8 cells a
// row, two rows; tile 2 is black on its left half, white on its right; tile 1 is green in
// palette 0's art and blue in palette 1's.
func TestRun_GameScreenComposesInPriorityOrder(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.screen
import std.game.planes
import std.game.planes.{ FRONT, FLIP_X, palette }
import std.game.sprites
import std.game.sprites.{ Sprite }

let main = () -> u8 => {
  if !screen.open("layers", 32, 16) { return 2 }
  var tiles: [192]u32 = #[0; 192]
  for row in 0..<8 {
    for column in 0..<8 {
      tiles[row * 24 + 8 + column] = 0xFF00FF00
      tiles[row * 24 + 16 + column] = if column < 4 { 0xFF000000 } else { 0xFFFFFFFF }
    }
  }
  var art: [64]u32 = #[0xFFFF0000; 64]
  screen.load_tiles(3, tiles)
  var blue = tiles
  for row in 0..<8 {
    for column in 0..<8 { blue[row * 24 + 8 + column] = 0xFF0000FF }
  }
  screen.load_tiles(3, blue, 1)
  screen.load_sprites(8, art)
  let behind: [8]u32 = #[1, 1, 1, palette(1) | 1, 0, 2, FLIP_X | 2, 0]
  let front: [8]u32 = #[0, FRONT | 2, FRONT | 2, 0, 0, 0, 0, 0]
  planes.write_plane(planes.PLANE_B, behind, 4)
  planes.write_plane(planes.PLANE_A, front, 4)
  while screen.running() {
    sprites.clear()
    sprites.add(Sprite { x: 0.0, y: 0.0, width: 8.0, height: 8.0, sheet_x: 0.0, sheet_y: 0.0 })
    sprites.add(Sprite { x: 8.0, y: 0.0, width: 8.0, height: 8.0, sheet_x: 0.0, sheet_y: 0.0 })
    sprites.add(Sprite { x: 16.0, y: 0.0, width: 8.0, height: 8.0, sheet_x: 0.0, sheet_y: 0.0, front: true })
    screen.show()
  }
  screen.close()
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	frame := playGame(t, src, "--frames", "1")
	red, white, black, blue := [3]byte{255, 0, 0}, [3]byte{255, 255, 255}, [3]byte{0, 0, 0}, [3]byte{0, 0, 255}
	for _, c := range []struct {
		x, y int
		want [3]byte
		what string
	}{
		{2, 2, red, "a sprite over plane B's grass"},
		{9, 2, black, "a front cell over a sprite (its left half)"},
		{13, 2, white, "a front cell over a sprite (its right half)"},
		{21, 2, red, "a front sprite over a front cell"},
		{26, 2, blue, "plane B in palette 1, where nothing is in front"},
		{9, 10, black, "tile 2 as drawn"},
		{13, 10, white, "tile 2 as drawn"},
		{17, 10, white, "tile 2 mirrored"},
		{21, 10, black, "tile 2 mirrored"},
	} {
		if got := frame.at(c.x, c.y); got != c.want {
			t.Errorf("%s: (%d, %d) is %v, want %v", c.what, c.x, c.y, got, c.want)
		}
	}
}

// Tiles of another size: a plane of 16-pixel tiles drawn from art loaded at that size; a map
// of them met at 16 pixels a cell (and not at the default 8); an entity kept inside one by
// its 16-pixel cells; and set_fit choosing how the screen fills the window, here a window
// of the screen's own size, which every fit fills alike.
func TestRun_GameTilesOfOtherSizes(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.screen
import std.game.screen.{ Crop }
import std.game.planes
import std.game.sprites
import std.game.collision.{ Shape, Collider }
import std.game.entity.{ Animation, EntityKind }

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0.0, y: 0.0, width: 0.0, height: 0.0 }, layers: 0, mask: 0 }
const BODY: Collider = Collider { shape: Shape { x: 0.0, y: 0.0, width: 4.0, height: 4.0 }, layers: 0, mask: 1 }
const BOX: EntityKind = EntityKind {
  width: 8.0,
  height: 8.0,
  animation: STILL,
  colliders: #[BODY, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: 4.0,
  acceleration: 4.0,
  friction: 4.0,
  gravity: 0.0
}
const CELLS: [2]u32 = #[1, 2]
const OPEN: [2]u32 = #[1, 1]
const STARTS: [3]u32 = #[0, 0, 1]
const SOLID: [1]Collider = #[Collider { shape: Shape { x: 0.0, y: 0.0, width: 16.0, height: 16.0 }, layers: 1, mask: 0 }]

let main = () -> u8 => {
  // Tile 2 of a map of two 16-pixel cells is solid: met at x 20 in 16-pixel cells, where
  // 8-pixel ones would put x 20 off the map.
  if !BODY.hits_map(20.0, 4.0, CELLS, 2, 1, STARTS, SOLID, 16.0) { return 3 }
  if BODY.hits_map(20.0, 4.0, CELLS, 2, 1, STARTS, SOLID) { return 4 }
  // Kept inside a map two 16-pixel cells wide: stopped at 32 less its width.
  var b = BOX.spawn(0.0, 0.0)
  for _ in 0..<20 {
    b.push(1.0, 0.0)
    b.move_in(OPEN, 2, 1, STARTS, SOLID, true, 16.0)
  }
  if b.x() < 23.9 || b.x() > 24.1 { return 5 }

  if !screen.open("tiles", 32, 16) { return 2 }
  screen.set_fit(Crop)
  // Three 16-pixel tiles a row: blank, green, and black on the left half, white on the right.
  var tiles: [768]u32 = #[0; 768]
  for row in 0..<16 {
    for column in 0..<16 {
      tiles[row * 48 + 16 + column] = 0xFF00FF00
      tiles[row * 48 + 32 + column] = if column < 8 { 0xFF000000 } else { 0xFFFFFFFF }
    }
  }
  screen.load_tiles(3, tiles, 0, 16)
  planes.write_plane(planes.PLANE_B, CELLS, 2)
  while screen.running() {
    sprites.clear()
    screen.show()
  }
  screen.close()
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	frame := playGame(t, src, "--frames", "1")
	green, white, black := [3]byte{0, 255, 0}, [3]byte{255, 255, 255}, [3]byte{0, 0, 0}
	for _, c := range []struct {
		x, y int
		want [3]byte
		what string
	}{
		{4, 4, green, "tile 1 across its first 16 pixels"},
		{12, 12, green, "tile 1 to the bottom of its 16"},
		{20, 4, black, "tile 2's left half"},
		{28, 12, white, "tile 2's right half"},
	} {
		if got := frame.at(c.x, c.y); got != c.want {
			t.Errorf("%s: (%d, %d) is %v, want %v", c.what, c.x, c.y, got, c.want)
		}
	}
}

// ppm is a frame a game wrote with --ppm.
type ppm struct {
	w, h int
	rgb  []byte
}

func (p ppm) at(x, y int) [3]byte {
	i := (y*p.w + x) * 3
	return [3]byte{p.rgb[i], p.rgb[i+1], p.rgb[i+2]}
}

// playGame builds the std.game program at src and plays it headless with args, answering
// the last frame — skipping without SDL3, or where SDL cannot open its dummy window.
func playGame(t *testing.T, src string, args ...string) ppm {
	t.Helper()
	skipWithoutSDL3(t)
	setenv(t, "LYRA_STD", repoRoot(t))
	dir := t.TempDir()
	bin := filepath.Join(dir, "game")
	if _, stderr, code := captureRun(t, "build", "-o", bin, src); code != 0 {
		t.Fatalf("building exited %d\nstderr: %s", code, stderr)
	}
	shot := filepath.Join(dir, "frame.ppm")
	cmd := command(t, bin, append(args, "--ppm", shot)...)
	cmd.Env = append(cmd.Env, "SDL_VIDEODRIVER=dummy", "SDL_RENDER_DRIVER=software")
	out, err := cmd.CombinedOutput()
	if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 2 {
		t.Skipf("SDL could not open a dummy window here: %s", out)
	} else if err != nil {
		t.Fatalf("playing: %v\n%s", err, out)
	}
	return readPPM(t, shot)
}

// playGameInSimulator is playGame in the iOS Simulator: src built as an app (cmd/lyrac/app.go)
// and played there by `lyrac run --target ios-simulator`, in a real window, its frame written
// to this machine's disk. Skips without Xcode, a Simulator device or SDL3 built for it.
func playGameInSimulator(t *testing.T, src string, args ...string) ppm {
	t.Helper()
	requireSimulatorSDL3(t)
	shot := filepath.Join(t.TempDir(), "frame.ppm")
	runArgs := append([]string{"run", "--target", "ios-simulator", src, "--"}, args...)
	if _, stderr, code := captureRun(t, append(runArgs, "--ppm", shot)...); code != 0 {
		t.Fatalf("playing in the Simulator exited %d\nstderr: %s", code, stderr)
	}
	return readPPM(t, shot)
}

// readPPM reads the binary PPM a game wrote with `--ppm`.
func readPPM(t *testing.T, shot string) ppm {
	t.Helper()
	data, err := os.ReadFile(shot)
	if err != nil {
		t.Fatal(err)
	}
	var p ppm
	var maxval int
	n, err := fmt.Sscanf(string(data), "P6\n%d %d\n%d\n", &p.w, &p.h, &maxval)
	if err != nil || n != 3 || maxval != 255 {
		t.Fatalf("not a PPM: %v", err)
	}
	header := fmt.Appendf(nil, "P6\n%d %d\n255\n", p.w, p.h)
	if !bytes.HasPrefix(data, header) || len(data) != len(header)+p.w*p.h*3 {
		t.Fatalf("a PPM of %d bytes for %dx%d", len(data), p.w, p.h)
	}
	p.rgb = data[len(header):]
	return p
}

// What a modern sprite can do that a console's cannot, each over a blue backdrop: half
// see-through (white at alpha 0.5 is a mid lilac), tinted (white times red is red), added as
// light (red added to blue is magenta, where painting it would be red), shrunk about its middle
// (half size leaves its corner blue), and turned (half red, half green, turned 180° shows green
// where red was drawn).
func TestRun_GameSpritesFadeTintTurnGrowAndGlow(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.screen
import std.game.sprites
import std.game.sprites.{ Sprite }

let main = () -> u8 => {
  if !screen.open("sprites", 20, 4) { return 2 }
  screen.set_backdrop(0, 0, 255)
  // 8×4: a white square, then a square red on its left half and green on its right.
  var art: [32]u32 = #[0xFFFFFFFF; 32]
  for y in 0..<4 {
    for x in 4..<8 { art[y * 8 + x] = if x < 6 { 0xFFFF0000 } else { 0xFF00FF00 } }
  }
  screen.load_sprites(8, art)
  while screen.running() {
    sprites.clear()
    let white = Sprite { x: 0, y: 0, width: 4, height: 4, sheet_x: 0, sheet_y: 0 }
    sprites.add(Sprite { white | alpha: 0.5 })
    sprites.add(Sprite { white | x: 4, tint: 0xFF0000 })
    sprites.add(Sprite { white | x: 8, tint: 0xFF0000, additive: true })
    sprites.add(Sprite { white | x: 12, scale: 0.5 })
    sprites.add(Sprite { white | x: 16, sheet_x: 4, angle: 180 })
    screen.show()
  }
  screen.close()
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	frame := playGame(t, src, "--frames", "1")
	near := func(got, want [3]byte) bool {
		for i := range got {
			d := int(got[i]) - int(want[i])
			if d < -3 || d > 3 {
				return false
			}
		}
		return true
	}
	for _, c := range []struct {
		x, y int
		want [3]byte
		what string
	}{
		{1, 1, [3]byte{128, 128, 255}, "white at alpha 0.5 over blue"},
		{5, 1, [3]byte{255, 0, 0}, "white tinted red"},
		{9, 1, [3]byte{255, 0, 255}, "red added to blue"},
		{12, 0, [3]byte{0, 0, 255}, "the corner a half-size sprite leaves"},
		{13, 1, [3]byte{255, 255, 255}, "the half-size sprite's middle"},
		{16, 1, [3]byte{0, 255, 0}, "green where red was drawn, turned 180°"},
		{19, 1, [3]byte{255, 0, 0}, "red where green was drawn, turned 180°"},
	} {
		if got := frame.at(c.x, c.y); !near(got, c.want) {
			t.Errorf("%s: (%d, %d) is %v, want %v", c.what, c.x, c.y, got, c.want)
		}
	}
}

// A HUD over art the screen scales up: at art scale 4 a sprite of 2×2 covers 8×8 of the
// screen, while one drawn unscaled covers its own 2×2, and text from a font in the sprite art —
// the glyphs '0' and '1', a pixel wide — is drawn at either: "10" unscaled a pixel a letter,
// "0" scaled four. The screen counts in both: 6 × 2 of the art, 24 × 8 of its own.
func TestRun_GameDrawsAHUDAtTheScreensOwnPixels(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.screen
import std.game.sprites
import std.game.sprites.{ Sprite }
import std.game.text
import std.game.text.{ Font }

let main = () -> u8 => {
  if !screen.open("hud", 24, 8) { return 2 }
  screen.set_art_scale(4)
  if screen.width() != 6 || screen.height() != 2 { return 3 }
  if screen.full_width() != 24 || screen.full_height() != 8 { return 4 }
  // 4×2: a red square, then the glyphs '0' (white) and '1' (green), a pixel wide each.
  var art: [8]u32 = #[0xFFFF0000; 8]
  art[2] = 0xFFFFFFFF
  art[6] = 0xFFFFFFFF
  art[3] = 0xFF00FF00
  art[7] = 0xFF00FF00
  screen.load_sprites(4, art)
  let font = Font { sheet_x: 2, glyph_width: 1, glyph_height: 2, columns: 2, count: 2, first: 48 }
  if text.width(font, "10\n1") != 2.0 || font.glyph_of(50) != -1 { return 5 }
  if text.height(font, "1\n1") != 4.0 { return 7 }
  while screen.running() {
    sprites.clear()
    let red = Sprite { x: 0, y: 0, width: 2, height: 2, sheet_x: 0, sheet_y: 0 }
    sprites.add(red)
    sprites.add(Sprite { red | x: 8, unscaled: true })
    if (text.add(font, 12, 0, "10", true) - 2.0).abs() > 0.001 { return 6 }
    text.add(font, 4, 0, "0")
    // Kept to the bottom-right corner of the screen's own pixels.
    text.add_at(font, "1", 2, 2, 0, 0, true)
    screen.show()
  }
  screen.close()
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	frame := playGame(t, src, "--frames", "1")
	red, white, green, black := [3]byte{255, 0, 0}, [3]byte{255, 255, 255}, [3]byte{0, 255, 0}, [3]byte{0, 0, 0}
	for _, c := range []struct {
		x, y int
		want [3]byte
		what string
	}{
		{0, 0, red, "the scaled square's corner"},
		{7, 7, red, "the scaled square, four times its art"},
		{8, 0, red, "the unscaled square's corner"},
		{9, 1, red, "the unscaled square, its own 2×2"},
		{10, 0, black, "beside the unscaled square"},
		{8, 2, black, "below the unscaled square"},
		{12, 1, green, "'1' at a pixel a letter"},
		{13, 1, white, "'0' after it"},
		{14, 0, black, "after the unscaled text"},
		{16, 0, white, "the scaled '0''s corner"},
		{19, 7, white, "the scaled '0', four times its glyph"},
		{20, 0, black, "after the scaled text"},
		{23, 6, green, "'1' kept to the bottom-right corner"},
		{23, 5, black, "above it"},
		{22, 7, black, "left of it"},
	} {
		if got := frame.at(c.x, c.y); got != c.want {
			t.Errorf("%s: (%d, %d) is %v, want %v", c.what, c.x, c.y, got, c.want)
		}
	}
}

// The world turned and grown about the screen's middle (screen.set_turn, a camera's angle
// and zoom): a plane's tile and a sprite composed on the stage and drawn turned, a sprite
// marked fixed left upright over them — at the art's own size and at twice it.
func TestRun_GameScreenTurnsTheWorld(t *testing.T) {
	t.Parallel()
	const program = `import std.game.screen
import std.game.planes
import std.game.sprites
import std.game.sprites.{ Sprite }
import std.game.camera.{ Camera }

const CELLS: [4]u32 = #[1, 0, 0, 0]

let near = pure (a: f32, b: f32) -> bool => (a - b).abs() < 0.01

let main = () -> u8 => {
  let (px, py) = screen.turned_point(0.0, 0.0, 16.0, 16.0, 90.0, 1.0)
  if !near(px, 16.0) || !near(py, 0.0) { return 3 }
  let (zx, zy) = screen.turned_point(12.0, 4.0, 16.0, 16.0, 0.0, 2.0)
  if !near(zx, 16.0) || !near(zy, 0.0) { return 4 }
  if screen.turned_cover(16.0, 16.0, 0.0, 1.0) != (-1, -1, 17, 17) { return 5 }
  if screen.turned_cover(16.0, 16.0, 45.0, 1.0) != (-5, -5, 21, 21) { return 6 }
  if screen.turned_cover(16.0, 16.0, 0.0, 2.0) != (3, 3, 13, 13) { return 7 }
  if !screen.open("turn", %[1]d, %[1]d) { return 2 }
  screen.set_art_scale(%[2]d)
  // Tile 1 blue; the sprite art red, then green, two pixels each.
  var tiles: [128]u32 = #[0; 128]
  for row in 0..<8 {
    for column in 0..<8 { tiles[row * 16 + 8 + column] = 0xFF0000FF }
  }
  screen.load_tiles(2, tiles)
  screen.load_sprites(4, #[0xFFFF0000, 0xFFFF0000, 0xFF00FF00, 0xFF00FF00, 0xFFFF0000, 0xFFFF0000, 0xFF00FF00, 0xFF00FF00])
  planes.write_plane(planes.PLANE_B, CELLS, 2)
  var view = Camera { world_width: 16.0, world_height: 16.0, view_width: 16.0, view_height: 16.0, angle: %[3]s, zoom: %[4]s }
  while screen.running() {
    sprites.clear()
    view.turn_screen()
    sprites.add(Sprite { x: 0, y: 0, width: 2, height: 2, sheet_x: 2, sheet_y: 0, fixed: true })
    sprites.add(Sprite { x: 12, y: 12, width: 2, height: 2, sheet_x: 0, sheet_y: 0 })
    screen.show()
  }
  screen.close()
}
`
	blue, red, green, black := [3]byte{0, 0, 255}, [3]byte{255, 0, 0}, [3]byte{0, 255, 0}, [3]byte{0, 0, 0}
	type point struct {
		x, y int
		want [3]byte
		what string
	}
	for _, c := range []struct {
		name, angle, zoom string
		points            []point
	}{
		{"unturned", "0.0", "1.0", []point{
			{4, 4, blue, "the tile where it is"}, {12, 4, black, "beside it"},
			{13, 13, red, "the sprite where it is"}, {1, 1, green, "the fixed sprite"},
		}},
		{"a quarter turn", "90.0", "1.0", []point{
			{12, 4, blue, "the tile turned to the top right"}, {4, 4, black, "where it was"},
			{3, 13, red, "the sprite turned to the bottom left"}, {13, 13, black, "where it was"},
			{1, 1, green, "the fixed sprite, upright where it is"},
		}},
		{"a whole turn less a half", "-180.0", "1.0", []point{
			{12, 12, blue, "the tile turned to the bottom right"}, {4, 12, black, "the bottom left"},
			{3, 3, red, "the sprite turned to the top left"}, {1, 1, green, "the fixed sprite"},
		}},
		{"zoomed", "0.0", "2.0", []point{
			{4, 4, blue, "the tile grown to the middle"}, {7, 7, blue, "to its edge"},
			{12, 4, black, "beside it"}, {15, 15, black, "the sprite grown off the screen"},
			{1, 1, green, "the fixed sprite its own size"}, {2, 2, blue, "the tile beside it"},
		}},
	} {
		for _, scale := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s at %d", c.name, scale), func(t *testing.T) {
				t.Parallel()
				src := filepath.Join(t.TempDir(), "main.lyra")
				code := fmt.Sprintf(program, 16*scale, scale, c.angle, c.zoom)
				if err := os.WriteFile(src, []byte(code), 0o644); err != nil {
					t.Fatal(err)
				}
				frame := playGame(t, src, "--frames", "1")
				for _, p := range c.points {
					// The middle of the art's pixel, in the screen's.
					x, y := p.x*scale+scale/2, p.y*scale+scale/2
					if got := frame.at(x, y); got != p.want {
						t.Errorf("%s: (%d, %d) is %v, want %v", p.what, p.x, p.y, got, p.want)
					}
				}
			})
		}
	}
}

// A planet (std.game.ring): the unrolled map's points round it and back, an entity walking
// off a wrapping map's right edge coming in at its left — and stopped by a wall there — or
// rising above its top edge into the sky, a
// camera on the planet following and turning, and a ring plane drawn as four wedges, a colour
// each, round an empty core.
func TestRun_GameRingPlanesWrapRoundAPlanet(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.screen
import std.game.planes
import std.game.sprites
import std.game.sprites.{ Sprite }
import std.game.ring.{ Ring }
import std.game.camera.{ Camera, Zone }
import std.game.collision.{ Shape, Collider }
import std.game.entity.{ Animation, EntityKind }

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0.0, y: 0.0, width: 0.0, height: 0.0 }, layers: 0, mask: 0 }
const BODY: Collider = Collider { shape: Shape { x: 0.0, y: 0.0, width: 4.0, height: 4.0 }, layers: 0, mask: 1 }
const BOX: EntityKind = EntityKind {
  width: 4.0,
  height: 4.0,
  animation: STILL,
  colliders: #[BODY, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: 4.0,
  acceleration: 4.0,
  friction: 4.0,
  gravity: 0.0
}
const OPEN: [8]u32 = #[0, 0, 0, 0, 1, 1, 1, 1]
const WALLED: [8]u32 = #[1, 0, 0, 0, 1, 1, 1, 1]
const STARTS: [3]u32 = #[0, 0, 1]
const SOLID: [1]Collider = #[Collider { shape: Shape { x: 0.0, y: 0.0, width: 8.0, height: 8.0 }, layers: 1, mask: 0 }]
const PLANET: Ring = Ring { x: 16.0, y: 16.0, radius: 16.0, columns: 4 }
const WEDGES: [4]u32 = #[1, 2, 3, 4]

let near = pure (a: f32, b: f32) -> bool => (a - b).abs() < 0.01

let main = () -> u8 => {
  // Round the planet and back.
  if !near(PLANET.around(), 32.0) || !near(PLANET.angle_at(8.0), 90.0) { return 3 }
  let (tx, ty) = PLANET.world_at(0.0, 0.0)
  if !near(tx, 16.0) || !near(ty, 0.0) { return 4 }
  let (rx, ry) = PLANET.world_at(8.0, 4.0)
  if !near(rx, 28.0) || !near(ry, 16.0) { return 5 }
  let (ux, uy) = PLANET.unrolled_at(28.0, 16.0)
  if !near(ux, 8.0) || !near(uy, 4.0) { return 6 }
  let (lx, _) = PLANET.unrolled_at(4.0, 16.0)
  if !near(lx, 24.0) { return 7 }
  if !near(PLANET.wrapped(-4.0), 28.0) || !near(PLANET.toward(30.0, 2.0), 4.0) { return 8 }
  if !near(PLANET.toward(2.0, 30.0), -4.0) { return 9 }
  let placed = PLANET.placed(Sprite { x: 6.0, y: 0.0, width: 4.0, height: 4.0, sheet_x: 0, sheet_y: 0 }, 0.0, 0.0)
  if !near(placed.angle, 90.0) || !near(placed.x, 28.0) || !near(placed.y, 14.0) { return 10 }
  // Off the right edge and in at the left, sliding on from where it was.
  var b = BOX.spawn(20.0, 0.0)
  for _ in 0..<9 {
    b.push(1.0, 0.0)
    b.move_in(OPEN, 4, 0, STARTS, SOLID, true, 8.0, true)
  }
  if !near(b.x(), 24.0) || !near(b.was_x, 20.0) { return 11 }
  // A wall in the first column stops it at the right edge.
  var w = BOX.spawn(20.0, 0.0)
  for _ in 0..<9 {
    w.push(1.0, 0.0)
    w.move_in(WALLED, 4, 0, STARTS, SOLID, true, 8.0, true)
  }
  if !near(w.x(), 28.0) { return 12 }
  // Not wrapping, the map's edge stops it.
  var e = BOX.spawn(20.0, 0.0)
  for _ in 0..<9 {
    e.push(1.0, 0.0)
    e.move_in(OPEN, 4, 0, STARTS, SOLID)
  }
  if !near(e.x(), 28.0) { return 13 }
  // Wrapping, it has no top edge: it rises above the map, into the planet's sky.
  var up = BOX.spawn(4.0, 2.0)
  up.push(0.0, -1.0)
  for _ in 0..<2 { up.move_in(OPEN, 4, 0, STARTS, SOLID, true, 8.0, true) }
  if up.y() >= -1.0 { return 18 }
  // Not wrapping, the top edge stops it.
  var capped = BOX.spawn(4.0, 2.0)
  capped.push(0.0, -1.0)
  for _ in 0..<2 { capped.move_in(OPEN, 4, 0, STARTS, SOLID) }
  if !near(capped.y(), 0.0) { return 19 }
  // A camera on the planet follows him where he is in the world — not kept inside it — turned
  // so his ground is below him, and shows him there, turned with it.
  var view = Camera { world_width: 32.0, world_height: 32.0, view_width: 8.0, view_height: 8.0, ring: Some(PLANET) }
  view.zone = view.centred_zone(4.0, 4.0)
  view.follow(6.0, 0.0, 4.0, 4.0)
  if !near(view.x, 26.0) || !near(view.y, 12.0) || !near(view.angle, -90.0) { return 14 }
  let (sx, sy, turned) = view.shown(6.0, 0.0, 4.0, 4.0)
  if !near(sx, 2.0) || !near(sy, 2.0) || !near(turned, 90.0) { return 15 }
  // Whatever its zone — the middle third of a wider screen — it keeps him in the middle: the
  // screen turns about its middle, and him anywhere else would swing the planet round.
  var wide = Camera { world_width: 32.0, world_height: 32.0, view_width: 24.0, view_height: 12.0, ring: Some(PLANET) }
  wide.zone = Zone { left: 8.0, top: 4.0, right: 16.0, bottom: 8.0 }
  wide.follow(6.0, 0.0, 4.0, 4.0)
  if !near(wide.x, 18.0) || !near(wide.y, 10.0) { return 16 }
  wide.follow(10.0, 0.0, 4.0, 4.0)
  let (wx, wy, _) = wide.shown(10.0, 0.0, 4.0, 4.0)
  // At a whole pixel, so within one of the middle.
  if (wx - 10.0).abs() > 1.0 || (wy - 4.0).abs() > 1.0 { return 17 }

  if !screen.open("ring", 32, 32) { return 2 }
  // Tiles 1–4: blue, red, green, white.
  var tiles: [320]u32 = #[0; 320]
  let colours: [4]u32 = #[0xFF0000FF, 0xFFFF0000, 0xFF00FF00, 0xFFFFFFFF]
  for row in 0..<8 {
    for k in 0..<4 {
      for column in 0..<8 { tiles[row * 40 + (k + 1) * 8 + column] = colours[k] }
    }
  }
  screen.load_tiles(5, tiles)
  planes.write_plane(planes.PLANE_B, WEDGES, 4)
  planes.set_ring(planes.PLANE_B, PLANET)
  while screen.running() {
    sprites.clear()
    screen.show()
  }
  screen.close()
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	frame := playGame(t, src, "--frames", "1")
	blue, red, green, white, black := [3]byte{0, 0, 255}, [3]byte{255, 0, 0}, [3]byte{0, 255, 0}, [3]byte{255, 255, 255}, [3]byte{0, 0, 0}
	for _, c := range []struct {
		x, y int
		want [3]byte
		what string
	}{
		{22, 10, blue, "column 0, top to right"},
		{22, 22, red, "column 1, right to bottom"},
		{10, 22, green, "column 2, bottom to left"},
		{10, 10, white, "column 3, left to top"},
		{16, 16, black, "the core"},
		{2, 2, black, "outside the planet"},
	} {
		if got := frame.at(c.x, c.y); got != c.want {
			t.Errorf("%s: (%d, %d) is %v, want %v", c.what, c.x, c.y, got, c.want)
		}
	}
}

// std.game.bodies, run on the host: shapes' areas and turning inertia; on a flat map, a box
// landing upright, one over a ledge's edge tipping off it onto a side, a ball over a join
// between tiles staying where it landed, a box resting on a box, and a box shoved along the
// floor sliding over the joins without catching and stopping; a driven body pushing a box
// along; on a planet, things falling from above, its side and beneath towards its middle and
// resting on its ground; seen from above, a crate shoved sliding to a stop; bodies on layers
// neither looks for passing through each other, and one out of play staying put; a map's own
// colliders as ground, flat and bent round a planet; a body placed and read in the map; an
// entity as a body's picture (std.game.entity's bridge); a driven turn the short way round; and a
// driven body walked into a crate against a wall pressing into it, nothing squeezed out faster
// than the cap, and an entity backed off; and a hero falling onto a crate standing on it, the
// crate unmoved, and carried along when it is shoved; and a plank balanced on a triangle,
// level under a hero who weighs nothing, tipped to the floor by one who does; and a seesaw, a
// plank pinned to a fixed triangle's tip, tipped each way and never leaving it; and two planets
// in one space, a crate on each landing on its own planet's map, stepped in parts.
func TestRun_GameBodiesFallTumbleAndRest(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.bodies
import std.game.bodies.{ Space, Body }
import std.game.ring.{ Ring }
import std.game.collision.{ Shape, Collider }
import std.game.entity.{ Animation, EntityKind, Entity }

const SOLID: Shape = Shape { x: 0.0, y: 0.0, width: 8.0, height: 8.0 }
const STARTS: [3]u32 = #[0, 0, 1]
const SHAPES: [1]Collider = #[Collider { shape: SOLID, layers: 1, mask: 0 }]

let near = pure (x: f32, want: f32, within: f32) -> bool => (x - want).abs() <= within

let main = () -> u8 => {
  // Shapes: a box's area and inertia, a circle's, a triangle's corners.
  let crate = bodies.box(16.0, 16.0)
  if !near(crate.area(), 256.0, 0.01) { return 1 }
  if !near(crate.inertia(), 256.0 * 512.0 / 12.0, 1.0) { return 2 }
  if !near(bodies.circle(2.0).area(), 12.566, 0.01) { return 3 }
  let triangle = bodies.regular(3, 8.0)
  if !triangle.contains(0.0, 0.0) || triangle.contains(0.0, -8.5) || triangle.contains(0.0, 4.5) { return 4 }
  if !near(triangle.reach(), 8.0, 0.001) { return 5 }

  // A 20 × 10 map of 8-pixel tiles: a floor at row 8 (its top y 64), a ledge on row 4 over
  // columns 0–5 (its edge x 48).
  var cells: [200]u32 = #[0; 200]
  for c in 0..<20 { cells[8 * 20 + c] = 1 }
  for c in 0..<6 { cells[4 * 20 + c] = 1 }
  var space = Space {}
  let resting = space.add(bodies.body(crate, 120.0, 40.0))
  let tipping = space.add(bodies.body(crate, 52.0, 20.0))
  let ball = space.add(bodies.body(bodies.circle(6.0), 140.0, 10.0))
  let lower = space.add(bodies.body(crate, 90.0, 40.0))
  let upper = space.add(bodies.body(crate, 90.0, 20.0))
  for _ in 0..<240 { space.step(cells, 20, 0, STARTS, SHAPES) }
  // It lands on the floor, upright, a hair into it.
  let r = space.bodies[resting]
  if !near(r.y, 56.0, 0.2) || !near(r.x, 120.0, 0.5) || !near(r.angle, 0.0, 0.01) { return 10 }
  // Over the ledge's edge, it tips off, turning, and lands on a side below.
  let t = space.bodies[tipping]
  if !near(t.y, 56.0, 0.3) || t.x < 50.0 || t.angle.abs() < 1.0 { return 11 }
  let quarter = t.angle / 1.5707963
  if !near(quarter, f32(quarter.round()), 0.03) { return 12 }
  // A ball over a join between two tiles lands and stays: the join pushes it nowhere.
  let b = space.bodies[ball]
  if !near(b.x, 140.0, 0.05) || !near(b.y, 58.0, 0.2) { return 13 }
  // A box on a box rests on it.
  if !near(space.bodies[lower].y, 56.0, 0.3) || !near(space.bodies[upper].y, 40.0, 0.5) { return 14 }
  if !near(space.bodies[upper].x, 90.0, 1.0) || !near(space.bodies[upper].angle, 0.0, 0.02) { return 15 }
  // Shoved along the floor, a box slides across the joins without catching on one, and stops.
  space.bodies[resting].vx = 3.0
  for _ in 0..<120 { space.step(cells, 20, 0, STARTS, SHAPES) }
  let slid = space.bodies[resting]
  if slid.x < 125.0 || !near(slid.vx, 0.0, 0.01) || !near(slid.angle, 0.0, 0.02) { return 16 }

  // A driven body walked into a box pushes it along, and is not pushed back.
  var shove = Space {}
  let crate2 = shove.add(bodies.body(crate, 100.0, 56.0))
  let walker = shove.add(bodies.driven(bodies.box(10.0, 14.0), 70.0, 57.0))
  for k in 0..<60 {
    shove.bodies[walker].drive(70.0 + f32(k), 57.0, 0.0)
    shove.step(cells, 20, 0, STARTS, SHAPES)
  }
  if shove.bodies[walker].x < 129.0 { return 20 }
  if shove.bodies[crate2].x < 137.0 || !near(shove.bodies[crate2].y, 56.0, 0.3) { return 21 }

  // A planet: its ground from row 8 of a map 224 pixels from its middle, so 160. A box falls
  // onto it from above, a triangle from its right side and a ball from beneath — each pulled
  // towards the middle and resting on the ground there, the triangle on a side.
  var map: [3528]u32 = #[0; 3528]
  for row in 8..<28 { for c in 0..<126 { map[row * 126 + c] = 1 } }
  var world = Space { ring: Some(Ring { x: 400.0, y: 400.0, radius: 224.0, columns: 126 }) }
  let top = world.add(bodies.body(bodies.box(12.0, 12.0), 400.0, 170.0))
  let side = world.add(bodies.body(triangle, 620.0, 400.0))
  let under = world.add(bodies.body(bodies.circle(5.0), 400.0, 640.0))
  for _ in 0..<300 { world.step(map, 126, 0, STARTS, SHAPES) }
  let from_middle = pure (x: f32, y: f32) -> f32 => ((x - 400.0) * (x - 400.0) + (y - 400.0) * (y - 400.0)).sqrt()
  if !near(from_middle(world.bodies[top].x, world.bodies[top].y), 166.0, 0.3) { return 30 }
  if !near(from_middle(world.bodies[side].x, world.bodies[side].y), 164.0, 0.3) { return 31 }
  if !near(from_middle(world.bodies[under].x, world.bodies[under].y), 165.0, 0.3) { return 32 }
  if world.bodies[under].y < 400.0 || world.bodies[side].x < 400.0 { return 33 }

  // Seen from above: nothing pulls, and a crate shoved slides to a stop.
  var floor = Space {}
  let shoved = floor.add(Body { bodies.body(crate, 50.0, 50.0) | gravity: 0.0, slowing: 0.1, vx: 3.0 })
  for _ in 0..<60 { floor.step_alone() }
  let s = floor.bodies[shoved]
  if !near(s.vx, 0.0, 0.0001) || !near(s.x, 50.0 + 45.0, 2.0) || !near(s.y, 50.0, 0.0001) { return 40 }
  // Bodies on layers neither looks for pass through each other; one out of play stays put.
  var apart = Space {}
  apart.add(Body { bodies.body(crate, 100.0, 56.0) | layers: 2, mask: 1 })
  let through = apart.add(Body { bodies.body(crate, 100.0, 20.0) | layers: 2, mask: 1 })
  let asleep = apart.add(Body { bodies.body(crate, 160.0, 20.0) | alive: false })
  for _ in 0..<120 { apart.step(cells, 20, 0, STARTS, SHAPES) }
  if !near(apart.bodies[through].y, 56.0, 0.3) { return 41 }
  if !near(apart.bodies[asleep].y, 20.0, 0.0001) { return 42 }
  // A map with no solid tiles, its own collider a platform: a box lands on it.
  let empty: [200]u32 = #[0; 200]
  let platform: [1]Collider = #[Collider { shape: Shape { x: 0.0, y: 64.0, width: 160.0, height: 8.0 }, layers: 1, mask: 0 }]
  var own = Space {}
  let landed = own.add(bodies.body(crate, 80.0, 20.0))
  for _ in 0..<120 { own.step_with(empty, 20, 0, STARTS, SHAPES, platform) }
  if !near(own.bodies[landed].y, 56.0, 0.3) || !near(own.bodies[landed].angle, 0.0, 0.01) { return 43 }
  // Round a planet, the map's own collider all the way round, bent a tile at a time.
  let ground: [1]Collider = #[Collider { shape: Shape { x: 0.0, y: 64.0, width: 1008.0, height: 8.0 }, layers: 1, mask: 0 }]
  let no_cells: [3528]u32 = #[0; 3528]
  var round = Space { ring: Some(Ring { x: 400.0, y: 400.0, radius: 224.0, columns: 126 }) }
  let dropped = round.add(bodies.body(bodies.box(12.0, 12.0), 400.0, 170.0))
  let beside = round.add_at(bodies.body(bodies.box(12.0, 12.0), 0.0, 0.0), 300.0, 30.0)
  for _ in 0..<300 { round.step_with(no_cells, 126, 0, STARTS, SHAPES, ground) }
  if !near(from_middle(round.bodies[dropped].x, round.bodies[dropped].y), 166.0, 0.3) { return 44 }
  // Placed and read in the map: it falls straight down its column and rests upright there.
  let (mx, my, turned) = round.map_place(beside)
  if !near(mx, 300.0, 0.3) || !near(my, 58.0, 0.3) || !near(turned, 0.0, 0.5) { return 45 }

  // An entity as a body's picture: its first collider's box, landing on the floor.
  let still = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
  let none = Collider { shape: Shape { x: 0.0, y: 0.0, width: 0.0, height: 0.0 }, layers: 0, mask: 0 }
  let hull = Collider { shape: Shape { x: 1.0, y: 2.0, width: 14.0, height: 14.0 }, layers: 4, mask: 1 }
  let kind = EntityKind {
    width: 16.0,
    height: 16.0,
    animation: still,
    colliders: #[hull, none, none, none],
    collider_count: 1,
    max_speed: 0.0,
    acceleration: 0.0,
    friction: 0.0,
    gravity: 0.25,
  }
  var crate_entity = kind.spawn(112.0, 20.0)
  var flat = Space {}
  let (bx, by) = crate_entity.body_middle()
  let held = flat.add_at(crate_entity.rigid_body(), bx, by)
  if flat.bodies[held].layers != 4 || flat.bodies[held].mask != 1 || !near(flat.bodies[held].gravity, 0.25, 0.0) { return 50 }
  for _ in 0..<120 { flat.step(cells, 20, 0, STARTS, SHAPES) }
  let (rx, ry, rd) = flat.map_place(held)
  crate_entity.ride(rx, ry, rd)
  if !near(crate_entity.x(), 112.0, 0.3) || !near(crate_entity.y(), 48.0, 0.3) || !near(crate_entity.angle, 0.0, 0.5) { return 51 }
  if crate_entity.body_form(6).corners != 6 { return 52 }
  // A driven body turned from just short of a whole turn to just past it turns the short way.
  var turning = Body { bodies.driven(crate, 0.0, 0.0) | angle: 6.27 }
  turning.drive(0.0, 0.0, 0.01)
  if !near(turning.spin, 0.0232, 0.001) { return 53 }
  // Walked into a crate against a wall, a driven body presses into what cannot give way, and
  // nothing is squeezed out faster than half a tile an update; an entity backs off it.
  var walled = cells
  for row in 6..<8 { walled[row * 20 + 15] = 1 }
  var jam = Space {}
  let boxed = jam.add(bodies.body(crate, 112.0, 56.0))
  let walker = jam.add(bodies.driven(bodies.box(10.0, 14.0), 80.0, 57.0))
  var most: f32 = 0.0
  for k in 0..<30 {
    jam.bodies[walker].drive(80.0 + 2.0 * f32(k), 57.0, 0.0)
    jam.step(walled, 20, 0, STARTS, SHAPES)
    most = most.max(jam.bodies[walker].pressed)
    let squeezed = jam.bodies[boxed]
    if (squeezed.vx * squeezed.vx + squeezed.vy * squeezed.vy).sqrt() > 4.01 { return 54 }
  }
  if most < 1.0 { return 55 }
  var walking = kind.spawn(48.0, 40.0)
  walking.fx = 50.0
  walking.vx = 2.0
  walking.held_back(0.5)
  if !near(walking.x(), 50.0, 0.0) { return 56 }
  walking.held_back(2.0)
  if !near(walking.x(), 48.0, 0.0) || !near(walking.vx, 0.0, 0.0) { return 57 }
  // A hero falling onto a crate stands on it — on its top, on the floor, falling no further —
  // and is carried along with it when it is shoved.
  var carrier = Space {}
  let below = carrier.add(bodies.body(crate, 100.0, 56.0))
  var rider = kind.spawn(92.0, 20.0)
  let (sx, sy) = rider.body_middle()
  let riding = carrier.add_at(rider.driven_body(), sx, sy)
  for _ in 0..<90 { ride_update(rider, carrier, riding, cells) }
  if !rider.on_floor || !near(rider.y(), 32.0, 0.5) || !near(rider.vy, 0.0, 0.0) { return 60 }
  if !near(carrier.bodies[below].y, 56.0, 0.3) { return 61 }
  let start_hero = rider.x()
  let start_crate = carrier.bodies[below].x
  carrier.bodies[below].vx = 2.0
  for _ in 0..<20 { ride_update(rider, carrier, riding, cells) }
  let crate_went = carrier.bodies[below].x - start_crate
  if crate_went < 4.0 || !near(rider.x() - start_hero, crate_went, 1.0) || !rider.on_floor { return 62 }
  // A plank balanced on a triangle, a hero landing on its right end: weighing nothing, he
  // stands on it level; with a mass, he tips it down to the floor and rides down with it.
  for density in [0.0, 0.01] {
    var seesaw = Space {}
    seesaw.add(bodies.body(bodies.regular(3, 8.0), 100.0, 60.0, 1.0))
    let plank = seesaw.add(bodies.body(bodies.box(64.0, 4.0), 100.0, 50.0))
    var stander = kind.spawn(116.0, 20.0)
    let (px, py) = stander.body_middle()
    let on = seesaw.add_at(stander.driven_body(f32(density)), px, py)
    for _ in 0..<120 { ride_update(stander, seesaw, on, cells) }
    let tipped = seesaw.bodies[plank].angle
    if density > 0.0 {
      if tipped < 0.3 || stander.y() < 36.0 || !stander.on_floor { return 64 }
    } else if !near(tipped, 0.0, 0.001) || !near(stander.y(), 32.0, 0.5) {
      return 63
    }
  }
  // A seesaw: a fixed triangle, a plank pinned at its middle to the triangle's tip. A hero on
  // its right end tips it right, then on its left end left; the plank turns about the tip and
  // never leaves it, and the triangle never moves.
  var see = Space {}
  let pivot = see.add(Body { bodies.body(triangle, 100.0, 60.0) | fixed: true })
  let board = see.add(bodies.body(bodies.box(64.0, 4.0), 100.0, 52.0))
  see.pin_middle(board, pivot)
  var player = kind.spawn(116.0, 10.0)
  let (hx, hy) = player.body_middle()
  let her = see.add_at(player.driven_body(0.01), hx, hy)
  for _ in 0..<120 { ride_update(player, see, her, cells) }
  if see.bodies[board].angle < 0.3 { return 65 }
  player.fx = 70.0
  player.fy = 0.0
  player.vy = 0.0
  for _ in 0..<120 { ride_update(player, see, her, cells) }
  let b2 = see.bodies[board]
  let t2 = see.bodies[pivot]
  if b2.angle > -0.3 || !near(b2.x, 100.0, 0.1) || !near(b2.y, 52.0, 0.1) { return 66 }
  if !near(t2.x, 100.0, 0.0) || !near(t2.y, 60.0, 0.0) || !near(t2.angle, 0.0, 0.0) { return 67 }
  // Two planets in one space, a crate on each: each pulled by its own planet's middle and
  // landing on its own map, stepped in parts — and placed and read in its own planet's map.
  let near_planet = Ring { x: 400.0, y: 400.0, radius: 224.0, columns: 126 }
  let far_planet = Ring { x: 1100.0, y: 500.0, radius: 160.0, columns: 126 }
  var two = Space { planets: [near_planet, far_planet] }
  let here = two.add_at(bodies.body(bodies.box(12.0, 12.0), 0.0, 0.0), 100.0, 30.0, 0.0, 0)
  let there = two.add_at(bodies.body(bodies.box(12.0, 12.0), 0.0, 0.0), 500.0, 30.0, 0.0, 1)
  for _ in 0..<200 {
    two.begin_step()
    two.touch_planet(0, map, 126, 0, STARTS, SHAPES)
    two.touch_planet(1, map, 126, 0, STARTS, SHAPES)
    two.end_step()
  }
  let (hx, hy, ha) = two.map_place(here)
  let (tx, ty, ta) = two.map_place(there)
  if !near(hx, 100.0, 0.5) || !near(hy, 58.0, 0.3) || !near(ha, 0.0, 0.5) { return 70 }
  if !near(tx, 500.0, 0.5) || !near(ty, 58.0, 0.3) || !near(ta, 0.0, 0.5) { return 71 }
  0
}

/// An update of a hero (gravity, no map) driven among the space's bodies as body riding:
/// moved, driven, the space stepped over the cells, backed off a jam and carried.
let ride_update = (hero: mut Entity, space: mut Space, riding: i64, cells: ref [200]u32) -> void => {
  hero.was_x = hero.fx
  hero.was_y = hero.fy
  hero.vy += 0.25
  hero.fx += hero.vx
  hero.fy += hero.vy
  let (x, y) = hero.body_middle()
  space.drive_at(riding, x, y, hero.angle)
  space.step(cells, 20, 0, STARTS, SHAPES)
  hero.held_back(space.bodies[riding].pressed)
  let (dx, dy, lift, standing) = space.carried(riding)
  hero.carried_by(dx, dy, lift, standing)
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := captureRun(t, "run", src); code != 0 {
		t.Errorf("case %d failed; stderr: %s", code, stderr)
	}
}

// std.game.flight, run on the host: the nearest planet by its top edge; a craft stood on a
// planet, upright, its way up the ground's; thrust off the ground and climbing; falling slowly
// and upright onto the second planet, landing and standing on its ground; on its side,
// bouncing off; a camera eased the short way round, zoomed by steps, followed in the world on
// no planet; a camera grounded on another planet or in the world, as an entity is drawn; and a
// lander's engine wrecking a craft come down on its side, still there until put back, and whether
// a touch would land it.
func TestRun_GameCraftsFlyBetweenPlanets(t *testing.T) {
	t.Parallel()
	skipWithoutSDL3(t)
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.flight
import std.game.flight.{ Craft, Engine }
import std.game.ring.{ Ring, OnPlanet, InWorld, up_angle_at }
import std.game.camera.{ Camera }
import std.game.collision.{ Shape, Collider }

const SOLID: Shape = Shape { x: 0.0, y: 0.0, width: 8.0, height: 8.0 }
const STARTS: [3]u32 = #[0, 0, 1]
const SHAPES: [1]Collider = #[Collider { shape: SOLID, layers: 1, mask: 0 }]
/// Two planets: 126 columns, ground from row 8, their tops 224 and 160 pixels from their middles.
const PLANETS: [2]Ring = #[
  Ring { x: 400.0, y: 400.0, radius: 224.0, columns: 126 },
  Ring { x: 1100.0, y: 500.0, radius: 160.0, columns: 126 },
]
const ENGINE: Engine = Engine {}

let near = pure (x: f32, want: f32, within: f32) -> bool => (x - want).abs() <= within

let main = () -> u8 => {
  let map = ground_map()
  let hits = pure (c: Collider, x: f32, y: f32) -> bool => c.hits_map(x, y, map, 126, 0, STARTS, SHAPES, 8.0, true)
  // Nearest by the top edge.
  if flight.nearest(PLANETS, 700.0, 400.0) != 0 || flight.nearest(PLANETS, 900.0, 450.0) != 1 { return 1 }
  // Stood on planet 0 at the top of its map, upright, its up the ground's.
  var ship = Craft { x: 0.0, y: 0.0, width: 12.0, height: 24.0 }
  ship.land_at(0, PLANETS[0], 0.0, 52.0)
  if !near(ship.x, 400.0, 0.01) || !near(ship.y, 400.0 - 172.0, 0.01) || !near(ship.angle, 0.0, 0.01) { return 2 }
  ship.update(PLANETS, false, 0.0, ENGINE)
  if ship.landed != 0 || !near(ship.x, 400.0, 0.01) { return 3 }
  // Round on planet 0, its way up the ground's there.
  ship.land_at(0, PLANETS[0], 252.0, 52.0)
  if !near(ship.up_angle(PLANETS), PLANETS[0].angle_at(252.0), 0.01) || !near(ship.angle, 90.0, 0.01) { return 4 }
  // Thrust: off the ground along its nose, higher every update.
  ship.land_at(0, PLANETS[0], 0.0, 52.0)
  var before = ship.height_over(PLANETS[0])
  for _ in 0..<30 {
    ship.update(PLANETS, true, 0.0, ENGINE)
    if ship.touch(0, PLANETS[0], hits, ENGINE) { return 5 }
  }
  if ship.landed != -1 || ship.height_over(PLANETS[0]) < before + 20.0 { return 6 }
  // A planet that moved under it while nothing updated it — a moon going round — it takes off
  // from where it stands there now, not where it landed.
  ship.land_at(0, PLANETS[0], 0.0, 52.0)
  let moved: [2]Ring = #[Ring { PLANETS[0] | x: 300.0 }, PLANETS[1]]
  ship.update(moved, true, 0.0, ENGINE)
  if ship.landed != -1 || !near(ship.x, 300.0, 0.01) || ship.y > 400.0 - 172.0 { return 31 }
  // Over planet 1's top, upright and falling slowly: it lands there, standing on its ground
  // (its middle half its height over the ground's top, 64 down the map).
  var lander = Craft { x: 1100.0, y: 500.0 - 160.0 - 30.0, width: 12.0, height: 24.0 }
  var landed_after = -1
  for t in 0..<200 {
    lander.update(PLANETS, false, 0.0, ENGINE)
    if lander.touch(1, PLANETS[1], hits, ENGINE) && lander.landed == 1 { landed_after = t }
    if lander.landed == 1 { break }
  }
  if landed_after < 0 || lander.bumped { return 7 }
  if !near(lander.at_y, 64.0 - 12.0, 0.6) || !near(lander.angle, 0.0, 0.5) { return 8 }
  // Coming down on its side, it bounces off, not landed.
  var side = Craft { x: 1100.0, y: 500.0 - 160.0 - 30.0, width: 12.0, height: 24.0, angle: 90.0 }
  var bumped = false
  for _ in 0..<200 {
    side.update(PLANETS, false, 0.0, ENGINE)
    let _ = side.touch(1, PLANETS[1], hits, ENGINE)
    if side.bumped { bumped = true }
    if side.landed >= 0 { return 9 }
  }
  if !bumped { return 10 }
  // A camera eased the short way round, and zoomed by steps.
  var view = Camera { world_width: 2000.0, world_height: 1000.0, view_width: 320.0, view_height: 224.0, angle: 170.0 }
  view.ease_angle(-170.0, 5.0)
  if !near(view.angle, 175.0, 0.01) { return 11 }
  view.ease_zoom(0.5, 0.1)
  if !near(view.zoom, 0.9, 0.001) { return 12 }
  // Followed in the world: centred, on no planet.
  view.ring = Some(PLANETS[0])
  view.follow_in_world(1000.0, 300.0, 12.0, 24.0)
  if view.ring.is_some() || !near(view.x, 1000.0 + 6.0 - 160.0, 0.5) || !near(view.y, 300.0 + 12.0 - 112.0, 0.5) { return 13 }
  // Grounded on a planet: shown by that planet, whatever the camera's.
  let on_far = view.grounded(OnPlanet(PLANETS[1]))
  match on_far.ring {
    Some(r) => { if !near(r.x, 1100.0, 0.0) { return 14 } },
    None => return 15,
  }
  if view.grounded(InWorld).ring.is_some() { return 16 }
  if !near(up_angle_at(PLANETS[1], 1100.0 + 50.0, 500.0), 90.0, 0.01) { return 17 }
  // A lander's engine: on its side it is wrecked where it struck, and stays there.
  let lander_engine = Engine { crashes: true }
  var wreck = Craft { x: 1100.0, y: 500.0 - 160.0 - 30.0, width: 12.0, height: 24.0, angle: 90.0 }
  for _ in 0..<200 {
    wreck.update(PLANETS, false, 0.0, lander_engine)
    let _ = wreck.touch(1, PLANETS[1], hits, lander_engine)
    if wreck.crashed { break }
  }
  if !wreck.crashed || wreck.landed >= 0 || wreck.bumped { return 20 }
  let (wx, wy) = (wreck.x, wreck.y)
  wreck.update(PLANETS, true, 1.0, lander_engine)
  if !near(wreck.x, wx, 0.0) || !near(wreck.y, wy, 0.0) || wreck.touch(1, PLANETS[1], hits, lander_engine) { return 21 }
  // Put back, it stands again.
  wreck.land_at(1, PLANETS[1], 0.0, 52.0)
  if wreck.crashed || wreck.landed != 1 { return 22 }
  // Slow and upright over the ground, safe; fast or tilted, not.
  let hover = Craft { x: 1100.0, y: 500.0 - 120.0, width: 12.0, height: 24.0, vy: 0.5 }
  if !hover.safe_on(PLANETS[1], ENGINE) { return 23 }
  if Craft { hover | vy: 3.0 }.safe_on(PLANETS[1], ENGINE) || Craft { hover | angle: 50.0 }.safe_on(PLANETS[1], ENGINE) { return 24 }
  // Fuel: a tenth a burn, ten updates of thrust empty the tank; then it thrusts no more and
  // falls back, standing where it was — and refuelled, it leaves again.
  let thirsty = Engine { burn: 0.1 }
  var tanker = Craft { x: 0.0, y: 0.0, width: 12.0, height: 24.0 }
  tanker.land_at(1, PLANETS[1], 0.0, 52.0)
  for _ in 0..<10 { tanker.update(PLANETS, true, 0.0, thirsty) }
  if tanker.landed >= 0 || tanker.fuel > 0.001 || tanker.burns(true, thirsty) { return 25 }
  let climbing = tanker.vy
  tanker.update(PLANETS, true, 0.0, thirsty)
  if tanker.vy <= climbing { return 26 }
  for _ in 0..<600 {
    tanker.update(PLANETS, true, 0.0, thirsty)
    let _ = tanker.touch(1, PLANETS[1], hits, thirsty)
    if tanker.landed >= 0 { break }
  }
  if tanker.landed != 1 || tanker.fuel > 0.001 { return 27 }
  tanker.update(PLANETS, true, 0.0, thirsty)
  if tanker.landed != 1 { return 28 }
  tanker.refuel(0.4)
  tanker.refuel(0.8)
  if !near(tanker.fuel, 1.0, 0.0) || !tanker.burns(true, ENGINE) { return 29 }
  tanker.update(PLANETS, true, 0.0, thirsty)
  if tanker.landed >= 0 || !near(tanker.fuel, 0.9, 0.0001) { return 30 }
  0
}

/// A planet's map: 126 columns, solid from row 8 down.
let ground_map = pure () -> [3528]u32 => {
  var map: [3528]u32 = #[0; 3528]
  for r in 8..<28 { for c in 0..<126 { map[r * 126 + c] = 1 } }
  map
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := captureRun(t, "run", src); code != 0 {
		t.Errorf("case %d failed; stderr: %s", code, stderr)
	}
}

// examples/game/wisps.lyra played headless, 150 frames holding right and down: it runs and
// shows its screen — the night's dark field, and the wisp gone right and down, its light the
// brightest thing about it.
func TestRun_GameWispsPlaysItself(t *testing.T) {
	checkWisps(t, playGame(t, filepath.Join(repoRoot(t), "examples", "game", "wisps.lyra"),
		"--frames", "150", "--hold", "right,down"))
}

// The games played as apps in the iOS Simulator (cmd/lyrac/app.go: SDL started through
// SDL_RunApp, UIKit's window — the whole screen, its real pixels, the game ×5 in it — SDL's
// Metal renderer): the walker's frame is the Mac's byte for byte, read back at the game's own
// size, and the wisps' is the same picture — not the same bytes, since the Metal renderer
// rounds a blend and samples a turned sprite otherwise than the software one does.
func TestRun_GamesPlayTheSameInTheIOSSimulator(t *testing.T) {
	walker := filepath.Join(repoRoot(t), "examples", "game", "walker.lyra")
	args := []string{"--frames", "30", "--hold", "right"}
	ios := playGameInSimulator(t, walker, args...)
	mac := playGame(t, walker, args...)
	if ios.w != mac.w || ios.h != mac.h || !bytes.Equal(ios.rgb, mac.rgb) {
		t.Errorf("the walker's frame in the Simulator (%dx%d) is not the Mac's (%dx%d)", ios.w, ios.h, mac.w, mac.h)
	}
	// A finger on the screen's pad's right arm walks him as holding right does: the phone's
	// controls, through the same hit test a finger takes (`--touch`).
	touched := playGameInSimulator(t, walker, "--frames", "30", "--touch", "right")
	if !bytes.Equal(touched.rgb, mac.rgb) {
		t.Errorf("a finger on the pad's right arm did not walk him as holding right does")
	}
	checkWisps(t, playGameInSimulator(t, filepath.Join(repoRoot(t), "examples", "game", "wisps.lyra"),
		"--frames", "150", "--hold", "right,down"))
}

// A `lyrac run` stopped as Vega stops one — SIGTERM, to lyrac alone — ends the app it launched
// in the Simulator, which the signal never reaches: the run's last progress line says it is
// running, and once lyrac has gone the app is no longer among the Simulator's processes.
func TestRun_AStoppedRunEndsItsAppInTheSimulator(t *testing.T) {
	requireSimulatorSDL3(t)
	device, err := simulatorDevice()
	if err != nil {
		t.Skip(err)
	}
	walker := filepath.Join(repoRoot(t), "examples", "game", "walker.lyra")
	cmd := asLyrac(t, "run", "--progress", "--target", "ios-simulator", walker)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	said := bufio.NewScanner(stderr)
	running := false
	for !running && said.Scan() {
		running = said.Text() == "progress: 100% running"
	}
	if !running {
		t.Fatalf("lyrac never said the game was running")
	}
	app := "UIKitApplication:dev.lyra.walker"
	listed := func() bool {
		out, _ := command(t, "xcrun", "simctl", "spawn", device, "launchctl", "list").Output()
		return strings.Contains(string(out), app)
	}
	for i := 0; i < 50 && !listed(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if !listed() {
		t.Fatalf("the walker never showed among the Simulator's processes")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	go io.Copy(io.Discard, stderr)
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		t.Fatalf("lyrac had not ended 20s after it was stopped")
	}
	for i := 0; i < 50 && listed(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if listed() {
		t.Errorf("the walker was still running after its lyrac was stopped")
	}
}

// The screen's pad on a phone (std.game.pad's touch_layout): on a 2556 × 1179 screen held
// sideways — an iPhone's real pixels — a finger in the d-pad's right arm holds right, one in its
// top-left corner up and left, its middle nothing; A, B and C sit bottom right and Start top
// right; two fingers hold both their buttons, and one off every button nothing. The points
// are worked out here from the layout's rule (a unit 0.13 of the short side, half a unit of
// margin), not read from it.
func TestRun_GameTouchPadLayout(t *testing.T) {
	t.Parallel()
	requireCC(t)
	// The layout is pure, but std.game.pad imports SDL3, which the program links.
	skipWithoutSDL3(t)
	setenv(t, "LYRA_STD", repoRoot(t))
	const w, h = 2556.0, 1179.0
	unit := h * 0.13
	margin := unit / 2
	dpadLeft, dpadTop := margin, h-margin-3*unit
	cell := func(col, row float64) (float64, float64) {
		return dpadLeft + (col+0.5)*unit, dpadTop + (row+0.5)*unit
	}
	face := func(k float64) (float64, float64) {
		return w - margin - unit*(3.6-1.2*k) + unit/2, h - margin - 2*unit + unit/2
	}
	type point struct{ x, y float64 }
	at := func(x, y float64) point { return point{x, y} }
	cases := []struct {
		points []point
		want   int
		what   string
	}{
		{[]point{at(cell(2, 1))}, 0x0008, "the d-pad's right arm holds right"},
		{[]point{at(cell(0, 0))}, 0x0005, "its top-left corner holds up and left"},
		{[]point{at(cell(1, 1))}, 0, "its middle holds nothing"},
		{[]point{at(cell(1, 2))}, 0x0002, "its bottom arm holds down"},
		{[]point{at(face(0))}, 0x0040, "A, the first face button"},
		{[]point{at(face(2))}, 0x0020, "C, the last"},
		{[]point{at(w-margin-unit*0.6, margin+unit*0.25)}, 0x0080, "Start, top right"},
		{[]point{at(cell(2, 1)), at(face(1))}, 0x0018, "two fingers: right and B"},
		{[]point{at(w/2, h/2)}, 0, "the middle of the screen holds nothing"},
	}
	var src strings.Builder
	src.WriteString("import std.game.pad\n\nlet main = () -> u8 => {\n  let layout = pad.touch_layout(2556.0, 1179.0)\n")
	for _, c := range cases {
		var pts []string
		for _, p := range c.points {
			pts = append(pts, fmt.Sprintf("(%.3f, %.3f)", p.x, p.y))
		}
		fmt.Fprintf(&src, "  println(\"${pad.touched(layout, [%s])}\")\n", strings.Join(pts, ", "))
	}
	src.WriteString("  0\n}\n")
	file := filepath.Join(t.TempDir(), "layout.lyra")
	if err := os.WriteFile(file, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := captureRun(t, "run", file)
	if code != 0 {
		t.Fatalf("exit %d; %s", code, stderr)
	}
	got := strings.Fields(stdout)
	if len(got) != len(cases) {
		t.Fatalf("printed %q", stdout)
	}
	for i, c := range cases {
		if got[i] != fmt.Sprint(c.want) {
			t.Errorf("%s: buttons %s, want %d", c.what, got[i], c.want)
		}
	}
}

// checkWisps says whether frame is wisps.lyra held right and down: the wisp's light bottom
// right on a dark field.
func checkWisps(t *testing.T, frame ppm) {
	t.Helper()
	if frame.w != 384 || frame.h != 216 {
		t.Fatalf("the frame is %dx%d, want 384x216", frame.w, frame.h)
	}
	bright := func(x, y int) int {
		p := frame.at(x, y)
		return int(p[0]) + int(p[1]) + int(p[2])
	}
	// Held right and down from the middle, the wisp is in the bottom-right corner by now.
	brightest, bx, by := 0, 0, 0
	for y := 0; y < frame.h; y++ {
		for x := 0; x < frame.w; x++ {
			if b := bright(x, y); b > brightest {
				brightest, bx, by = b, x, y
			}
		}
	}
	if bx < 300 || by < 150 || brightest < 600 {
		t.Errorf("the brightest pixel is (%d, %d), %d — want the wisp's light, bright, bottom right", bx, by, brightest)
	}
	if bright(150, 100) > 450 {
		t.Errorf("the field at (150, 100) is %d bright: the night is not dark", bright(150, 100))
	}
}

// TestRun_GameSavesAndTalks is the Genesis's save and text box tests on std.game: a font of
// one-pixel glyphs (the space blue, every other white) types "HELLO THERE FRIEND!" into the
// same box, which must place its letters as std.genesis.text's does, a pixel a cell; and a
// save made by one run (`--save PATH`) is found by the next, a pixel at (9, 5) red the first
// time and green the second.
func TestRun_GameSavesAndTalks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.screen
import std.game.sprites
import std.game.sprites.{ Sprite }
import std.game.save
import std.game.text.{ Font, TextBox }

const WORDS: string = "HELLO THERE FRIEND!"

let main = () -> u8 => {
  if !screen.open("talk", 10, 6) { return 2 }
  // Glyphs ' ' to 'Z', a pixel each — the space blue, the rest white — then green and red.
  var art: [61]u32 = #[0xFFFFFFFF; 61]
  art[0] = 0xFF0000FF
  art[59] = 0xFF00FF00
  art[60] = 0xFFFF0000
  screen.load_sprites(61, art)
  let font = Font { glyph_width: 1, glyph_height: 1, columns: 61, count: 59 }
  var kept: [4]u8 = #[0, 0, 0, 0]
  var found = save.load(kept) && kept[0] == 7 && kept[3] == 42
  if !found {
    kept = #[7, 1, 2, 42]
    save.store(kept)
  }
  var talk = TextBox { x: 0, y: 0, width: 8, height: 5, font: font }
  talk.open()
  while screen.running() {
    for _ in 0..<screen.updates_due() { talk.update(WORDS) }
    sprites.clear()
    talk.draw()
    sprites.add(Sprite { x: 9, y: 5, width: 1, height: 1, sheet_x: if found { 59 } else { 60 }, sheet_y: 0 })
    screen.show()
  }
  screen.close()
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(dir, "kept.bin")
	cells := func(frame ppm) string {
		var b strings.Builder
		for y := 0; y < 5; y++ {
			for x := 0; x < 8; x++ {
				switch frame.at(x, y) {
				case [3]byte{255, 255, 255}:
					b.WriteByte('#')
				case [3]byte{0, 0, 255}:
					b.WriteByte('.')
				default:
					b.WriteByte('?')
				}
			}
			b.WriteByte('\n')
		}
		return b.String()
	}
	whole := "........\n.#####..\n.#####..\n.######.\n........\n"
	first := playGame(t, src, "--frames", "100", "--save", kept)
	if got := cells(first); got != whole {
		t.Errorf("the box typed out:\n%s\nwant (as the Genesis's):\n%s", got, whole)
	}
	if got := first.at(9, 5); got != [3]byte{255, 0, 0} {
		t.Errorf("the first run found a save: %v", got)
	}
	file, err := os.ReadFile(kept)
	if err != nil || !bytes.Equal(file, []byte{'L', 'S', 0, 4, 0, 52, 7, 1, 2, 42}) {
		t.Errorf("the save file is % x (%v), want the Genesis's bytes", file, err)
	}
	second := playGame(t, src, "--frames", "10", "--save", kept)
	if got := second.at(9, 5); got != [3]byte{0, 255, 0} {
		t.Errorf("the second run found no save: %v", got)
	}
	if typed := strings.Count(cells(second), "#"); typed == 0 || typed >= 16 {
		t.Errorf("ten updates in, %d letters are typed:\n%s", typed, cells(second))
	}
}

// TestRun_GameTalksFlagsChooseItsLines is the Genesis's flags test on std.game.talk: a line
// said to a stranger once and passed over after, a line a friend hears, a choice setting a
// flag the game reads, a line no flag lets be said ending the talk, and the flags a save
// keeps put back.
func TestRun_GameTalksFlagsChooseItsLines(t *testing.T) {
	t.Parallel()
	// std.game links SDL3, though this program opens no window.
	skipWithoutSDL3(t)
	setenv(t, "LYRA_STD", repoRoot(t))
	dir := t.TempDir()
	src := filepath.Join(dir, "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.game.talk
import std.game.talk.{ Talk, Line, Choice, END, FLAG_BYTES }
import std.game.text.{ Font, TextBox }

const LINES: [3]Line = #[
  Line { who: "A", words: "HI", unless: 0, sets: 0, then: END },
  Line { who: "A", words: "AGAIN", needs: 0, first_choice: 0, choices: 2 },
  Line { who: "A", words: "NEVER", needs: 5, then: END },
]
const CHOICES: [2]Choice = #[Choice { words: "YES", sets: 3 }, Choice { words: "NO", then: 2 }]

let main = () -> void => {
  let font = Font { glyph_width: 1, glyph_height: 1, columns: 61, count: 59 }
  var t = Talk { box: TextBox { x: 0, y: 0, width: 14, height: 6, font: font } }
  t.start(LINES, CHOICES)
  println("stranger ${t.line} ${talk.flag(0)}")
  t.press(LINES, CHOICES)
  t.press(LINES, CHOICES)
  println("over ${t.talking()}")
  t.start(LINES, CHOICES)
  println("friend ${t.line}")
  t.press(LINES, CHOICES)
  t.press(LINES, CHOICES)
  println("picked ${talk.flag(3)} ${t.talking()}")
  t.start(LINES, CHOICES)
  t.press(LINES, CHOICES)
  t.choose(LINES, CHOICES, 1)
  t.press(LINES, CHOICES)
  println("never ${t.talking()} ${t.last_picked()}")
  talk.set_flag(200)
  talk.set_flag(256)
  let saved = talk.flags()
  var kept: [FLAG_BYTES]u8 = #[0; FLAG_BYTES]
  kept[0] = 1
  talk.keep_flags(kept)
  println("kept ${saved[0]} ${saved[25]} ${talk.flag(0)} ${talk.flag(3)} ${talk.flag(200)} ${talk.flag(256)}")
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, stderr, code := captureRun(t, "run", src)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := "stranger 0 true\nover false\nfriend 1\npicked true false\nnever false 1\nkept 9 1 true false false false\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}
