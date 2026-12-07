package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// std.genesis.entity's tests are plain Lyra, so they run on the host: each case answers
// its own exit code. A push speeds an entity up by its acceleration to its top speed and
// friction stops it; gravity falls, at most MAX_FALL; moving in a map stops an axis at a
// wall on a layer its colliders look for and at the map's edge, sliding along the other;
// turning beside a wall leaves its colliders unturned until they fit, so it is not stuck
// (10/02: the hero, walking down after walking left into a rock, could not move); and
// meeting is one-sided. Pushed both ways at once it goes no faster than its top speed
// (10/02: the hero walked diagonally 1.4 times as fast). A one-way collider, the map's or
// a tile's, is stood on from above and passed through from below and across. A map's own
// colliders, gathered by 64-pixel band, are searched only in the bands a collider reaches;
// and a map's edges, not kept in, stop nothing.
func TestRun_EntitiesMoveCollideAndMeet(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(`import std.genesis.collision
import std.genesis.collision.{ Shape, Collider }
import std.genesis.entity.{ Animation, EntityKind, MAX_FALL, visible }

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0, y: 0, width: 0, height: 0 }, layers: 0, mask: 0 }
// Feet off the sprite's middle, as the hero's are: x 2..12 of 16, 4..14 mirrored.
const FEET: Collider = Collider { shape: Shape { x: 2, y: 12, width: 10, height: 4 }, layers: 4, mask: 1 }
const HERO: EntityKind = EntityKind {
  width: 16,
  height: 16,
  animation: STILL,
  colliders: #[FEET, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: 512,
  acceleration: 128,
  friction: 256,
  gravity: 0
}
const STAR: EntityKind = EntityKind {
  width: 8,
  height: 8,
  animation: STILL,
  colliders: #[Collider { shape: Shape { x: 0, y: 0, width: 8, height: 8 }, layers: 8, mask: 0 }, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: 0,
  acceleration: 0,
  friction: 0,
  gravity: 0
}

let main = () -> u8 => {
  // Speeding up: 128 a frame to 512, then held there; friction 256 a frame to a stop.
  var e = HERO.spawn(10, 20)
  if e.x() != 10 || e.y() != 20 || e.vx != 0 { return 1 }
  e.push(1, 0)
  if e.vx != 128 { return 2 }
  for _ in 0..<10 { e.push(1, 0) }
  if e.vx != 512 { return 3 }
  e.push(0, 0)
  e.push(0, 0)
  if e.vx != 0 { return 4 }
  // Pushed both ways, each axis gains the acceleration over √2: 90.
  e.push(-1, -1)
  if e.vx != -90 || e.vy != -90 { return 5 }
  e.move()
  if e.fx != (10 << 8) - 90 || e.x() != 9 { return 6 }
  // Both ways at once: each axis's top speed and acceleration over √2 (181/256), so the
  // diagonal is the top speed — 362 a frame each way, about 512 along it.
  var diagonal = HERO.spawn(0, 0)
  diagonal.push(1, 1)
  if diagonal.vx != 90 || diagonal.vy != 90 { return 17 }
  for _ in 0..<10 { diagonal.push(1, -1) }
  if diagonal.vx != 362 || diagonal.vy != -362 { return 18 }
  // One axis let go: the other goes on to the full top speed.
  for _ in 0..<10 { diagonal.push(1, 0) }
  if diagonal.vx != 512 || diagonal.vy != 0 { return 19 }
  // Gravity: the vertical axis falls, whatever is pushed, at most MAX_FALL.
  var falling = EntityKind { HERO | gravity: 512 }.spawn(0, 0)
  for _ in 0..<10 { falling.push(0, -1) }
  if falling.vy != MAX_FALL { return 7 }

  // A 4×4 map of 8-pixel cells: a wall (the set's tile 1, its collider on layer 1) at
  // cell (2, 1), so pixels x 16..24, y 8..16.
  let cells: [16]u16 = #[0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0]
  let starts: [3]u16 = #[0, 0, 1]
  let tiles: [1]Collider = #[Collider { shape: Shape { x: 0, y: 0, width: 8, height: 8 }, layers: 1, mask: 0 }]
  // Walking right into it, the feet (y 12..16) at the wall's rows: stopped with the feet
  // touching it, x speed gone.
  var w = HERO.spawn(0, 0)
  for _ in 0..<20 {
    w.push(1, 0)
    w.move_in(cells, 4, 1, starts, tiles)
  }
  if w.x() != 4 || w.vx != 0 { return 8 }
  // Pushed right and down along it: the x axis stays stopped, the y axis slides on.
  let before = w.y()
  for _ in 0..<4 {
    w.push(1, 1)
    w.move_in(cells, 4, 1, starts, tiles)
  }
  if w.x() != 4 || w.y() <= before { return 9 }
  // The map's edge stops it as a wall does.
  var edge = HERO.spawn(0, 16)
  edge.push(-1, 0)
  edge.move_in(cells, 4, 1, starts, tiles)
  if edge.x() != 0 || edge.vx != 0 { return 10 }

  // Against the wall facing right (feet x 6..16), it turns left: mirrored, its feet would
  // be x 8..18, into the wall. They stay unturned, and walking down it gets past.
  var t = HERO.spawn(4, 0)
  t.mirrored = true
  for _ in 0..<30 {
    t.push(0, 1)
    t.move_in(cells, 4, 1, starts, tiles)
  }
  if t.y() < 10 { return 11 }
  if t.hit_mirrored != true { return 12 }

  // Meeting is one-sided: the star looks for nothing, the hero's feet look for layer 1 —
  // not the star's 8 — so neither meets the other until one looks for it.
  let star = STAR.spawn(4, 12)
  var hero = HERO.spawn(0, 0)
  if hero.meets(star) || star.meets(hero) { return 13 }
  var looking = EntityKind { HERO | colliders: #[Collider { FEET | mask: 8 }, NONE, NONE, NONE] }.spawn(0, 0)
  if !looking.meets(star) || star.meets(looking) { return 14 }
  // Facing the other way mirrors its colliders: feet x 4..14 still meet the star at 4..12.
  looking.mirrored = true
  if !looking.meets(star) { return 15 }
  if visible(-16, 0, 16, 16) || !visible(-15, 0, 16, 16) || visible(320, 0, 8, 8) { return 16 }

  // The map's own colliders (move_in_with): a box drawn on the map in its pixels, x 20..28,
  // on layer 1 — with no tile under it — stops the feet as a tile's would; one on layer 2,
  // which the feet do not look for, does not.
  let empty: [16]u16 = #[0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
  // One band of a map's own colliders, holding the one there is.
  let one_band: [2]u16 = #[0, 1]
  let none_here: [1]Collider = #[Collider { shape: Shape { x: 0, y: 0, width: 0, height: 0 }, layers: 0, mask: 0 }]
  let wall: [1]Collider = #[Collider { shape: Shape { x: 20, y: 0, width: 8, height: 32 }, layers: 1, mask: 0 }]
  var m = HERO.spawn(0, 0)
  for _ in 0..<20 {
    m.push(1, 0)
    m.move_in_with(empty, 4, 1, starts, tiles, one_band, wall)
  }
  if m.x() != 8 || m.vx != 0 { return 20 }
  let other: [1]Collider = #[Collider { shape: Shape { x: 20, y: 0, width: 8, height: 32 }, layers: 2, mask: 0 }]
  var past = HERO.spawn(0, 0)
  for _ in 0..<20 {
    past.push(1, 0)
    past.move_in_with(empty, 4, 1, starts, tiles, one_band, other)
  }
  if past.x() != 16 { return 21 }
  // A large box is compared whole: a floor 300 pixels wide.
  if !FEET.hits_any(100, 0, #[Collider { shape: Shape { x: 0, y: 14, width: 300, height: 8 }, layers: 1, mask: 0 }]) { return 22 }

  // A one-way platform on the map, y 20..24 across it: falling, the feet (y 12..16 of the
  // sprite) land on it, touching; jumping up from below into it passes; falling from
  // inside it goes on through; walking across a one-way wall passes.
  let platform: [1]Collider = #[Collider { shape: Shape { x: 0, y: 20, width: 32, height: 4 }, layers: 1, mask: 0, one_way: true }]
  let faller = EntityKind { HERO | gravity: 64 }
  var lands = faller.spawn(0, 0)
  for _ in 0..<40 {
    lands.push(0, 0)
    lands.move_in_with(empty, 4, 1, starts, tiles, one_band, platform)
  }
  if lands.y() != 4 || lands.vy != 0 { return 23 }
  var jumps = faller.spawn(0, 14)
  jumps.vy = -1024
  jumps.move_in_with(empty, 4, 1, starts, tiles, one_band, platform)
  if jumps.y() != 10 { return 24 }
  var drops = faller.spawn(0, 10)
  drops.vy = 256
  drops.move_in_with(empty, 4, 1, starts, tiles, one_band, platform)
  if drops.y() != 11 { return 25 }
  // The gate's top, y 15, a pixel into the feet: no move from above could reach it.
  let gate: [1]Collider = #[Collider { shape: Shape { x: 20, y: 15, width: 8, height: 17 }, layers: 1, mask: 0, one_way: true }]
  var walks = HERO.spawn(0, 0)
  for _ in 0..<20 {
    walks.push(1, 0)
    walks.move_in_with(empty, 4, 1, starts, tiles, one_band, gate)
  }
  if walks.x() != 16 { return 26 }
  // A tile's collider one-way too, its tile at cell (2, 2), pixels x 16..24, y 16..24:
  // jumped up into from below, then landed on from above.
  let low: [16]u16 = #[0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0]
  let ledge: [1]Collider = #[Collider { shape: Shape { x: 0, y: 0, width: 8, height: 8 }, layers: 1, mask: 0, one_way: true }]
  var under = faller.spawn(12, 14)
  under.vy = -1024
  under.move_in(low, 4, 1, starts, ledge)
  if under.y() != 10 { return 27 }
  var over = faller.spawn(12, 0)
  for _ in 0..<40 {
    over.push(0, 0)
    over.move_in(low, 4, 1, starts, ledge)
  }
  if over.y() != 0 || over.vy != 0 { return 28 }
  // Overlap without a move meets it as any collider; a move with no fall does not.
  if !FEET.hits_any(0, 8, platform) || FEET.hits_any_moving(0, 8, 8, platform) { return 29 }

  // Banded: three 64-pixel bands. A post at x 140..148 is band 2's; a beam x 40..100
  // reaches bands 0 and 1, so it is in both. Only the bands a collider reaches are
  // searched: the feet (x 2..12 of the entity) at x 126 reach x 128.. — band 2 — and meet
  // the post; at x 100 they reach bands 1 and 2 (x 102..112), and meet nothing there.
  let post = Collider { shape: Shape { x: 140, y: 0, width: 8, height: 32 }, layers: 1, mask: 0 }
  let beam = Collider { shape: Shape { x: 40, y: 12, width: 60, height: 4 }, layers: 1, mask: 0 }
  let bands: [4]u16 = #[0, 1, 2, 3]
  let banded: [3]Collider = #[beam, beam, post]
  if !FEET.hits_banded(132, 0, bands, banded) { return 30 }
  if FEET.hits_banded(100, 0, bands, banded) { return 31 }
  // Across two bands, the second is searched too: the feet at x 50 (52..62, band 0) and at
  // x 60 (62..72, bands 0 and 1) both meet the beam; the post only from band 2.
  if !FEET.hits_banded(50, 0, bands, banded) || !FEET.hits_banded(60, 0, bands, banded) { return 32 }
  let only_post: [4]u16 = #[0, 0, 0, 1]
  let post_alone: [1]Collider = #[post]
  if !FEET.hits_banded(130, 0, only_post, post_alone) { return 33 }
  // Off the map's edges, the first band and the last.
  let edges: [3]u16 = #[0, 1, 2]
  let left_wall = Collider { shape: Shape { x: -20, y: 0, width: 24, height: 32 }, layers: 1, mask: 0 }
  let right_wall = Collider { shape: Shape { x: 120, y: 0, width: 40, height: 32 }, layers: 1, mask: 0 }
  let walls: [2]Collider = #[left_wall, right_wall]
  if !FEET.hits_banded(-6, 0, edges, walls) || !FEET.hits_banded(140, 0, edges, walls) { return 34 }
  // An entity moved through banded colliders: walking right, it stops at the post.
  let wide: [64]u16 = #[0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
  var walker = HERO.spawn(100, 0)
  for _ in 0..<40 {
    walker.push(1, 0)
    walker.move_in_with(wide, 32, 1, starts, tiles, only_post, post_alone)
  }
  if walker.x() != 128 || walker.vx != 0 { return 35 }
  // A shape only in the second band a collider reaches: the feet at x 118 (120..130)
  // reach bands 1 and 2, and a post at 128..136, band 2's alone, is met.
  let second: [1]Collider = #[Collider { shape: Shape { x: 128, y: 0, width: 8, height: 32 }, layers: 1, mask: 0 }]
  if !FEET.hits_banded(118, 0, only_post, second) { return 36 }

  // Open edges (not kept in): the map's edges stop nothing. Falling, he leaves the 32-pixel
  // map's bottom; walking, its right side — where kept in, he stops at both.
  var drop = faller.spawn(0, 0)
  for _ in 0..<40 {
    drop.push(0, 0)
    drop.move_in_with(empty, 4, 1, starts, tiles, one_band, none_here, false)
  }
  if drop.y() <= 16 { return 37 }
  var out = HERO.spawn(0, 0)
  for _ in 0..<20 {
    out.push(1, 0)
    out.move_in_with(empty, 4, 1, starts, tiles, one_band, none_here, false)
  }
  if out.x() <= 16 || out.vx == 0 { return 38 }
  var kept = HERO.spawn(0, 0)
  for _ in 0..<20 {
    kept.push(1, 0)
    kept.move_in(empty, 4, 1, starts, tiles)
  }
  if kept.x() != 16 { return 39 }
  // Out past the left edge too, and a wall still stops it there.
  var back = HERO.spawn(0, 0)
  for _ in 0..<20 {
    back.push(-1, 0)
    back.move_in(empty, 4, 1, starts, tiles, false)
  }
  if back.x() >= 0 { return 40 }
  var walled = HERO.spawn(0, 0)
  for _ in 0..<20 {
    walled.push(1, 0)
    walled.move_in_with(empty, 4, 1, starts, tiles, one_band, wall, false)
  }
  if walled.x() != 8 { return 41 }
  0
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := captureRun(t, "run", src); code != 0 {
		t.Errorf("case %d failed; stderr: %s", code, stderr)
	}
}

// A kind's colliders may change by frame: an entity takes its frame's shapes from the game's
// table as it is drawn, so what it meets is what is shown, and a frame of no area meets
// nothing. A map stops it by the shapes of the frame it starts on: feet that lift on a stride
// do not let it sink to the floor, and a frame reaching into a wall does not wedge it (11/02,
// the platformer). Both runtimes, one case for case.
func TestRun_EntityShapesChangeByFrame(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	for _, rt := range []struct {
		name string
		repl *strings.Replacer
	}{
		{"genesis", strings.NewReplacer("@RT", "genesis", "@WORD", "u16", "@D", "", "@ONE", "256")},
		{"game", strings.NewReplacer("@RT", "game", "@WORD", "u32", "@D", ".0", "@ONE", "1.0")},
	} {
		t.Run(rt.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "main.lyra")
			if err := os.WriteFile(src, []byte(rt.repl.Replace(entityFrameShapesSource)), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, stderr, code := captureRun(t, "run", src); code != 0 {
				t.Errorf("case %d failed; stderr: %s", code, stderr)
			}
		})
	}
}

const entityFrameShapesSource = `import std.@RT.collision.{ Shape, Collider }
import std.@RT.entity.{ Animation, EntityKind, NO_FRAME_SHAPES }

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0@D, y: 0@D, width: 0@D, height: 0@D }, layers: 0, mask: 0 }
const REACH: Collider = Collider { shape: Shape { x: 0@D, y: 0@D, width: 10@D, height: 8@D }, layers: 4, mask: 9 }
const FEET: Collider = Collider { shape: Shape { x: 1@D, y: 7@D, width: 2@D, height: 1@D }, layers: 4, mask: 0 }
// Frame 0 short, frame 1 long, frame 2 not there.
const ROWS: [3]Shape = #[
  Shape { x: 0@D, y: 0@D, width: 10@D, height: 8@D },
  Shape { x: 0@D, y: 0@D, width: 30@D, height: 8@D },
  Shape { x: 0@D, y: 0@D, width: 0@D, height: 0@D },
]
const PAIRS: [4]Shape = #[
  Shape { x: 1@D, y: 7@D, width: 2@D, height: 1@D },
  Shape { x: 0@D, y: 0@D, width: 10@D, height: 8@D },
  Shape { x: 1@D, y: 7@D, width: 2@D, height: 1@D },
  Shape { x: 0@D, y: 0@D, width: 30@D, height: 8@D },
]
const STRETCHY: EntityKind = EntityKind {
  width: 16@D,
  height: 8@D,
  animation: STILL,
  colliders: #[REACH, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: @ONE,
  acceleration: @ONE,
  friction: 0@D,
  gravity: 0@D,
  frame_shapes: 0,
  steady_shapes: 0
}
const TWO: EntityKind = EntityKind {
  width: 16@D,
  height: 8@D,
  animation: STILL,
  colliders: #[FEET, REACH, NONE, NONE],
  collider_count: 2,
  max_speed: @ONE,
  acceleration: @ONE,
  friction: 0@D,
  gravity: 0@D,
  frame_shapes: 0,
  steady_shapes: 0
}
// Feet on the floor on frame 0 (bottom 8), lifted on frame 1 (bottom 4), starting on frame 0.
const STRIDES: [2]Shape = #[
  Shape { x: 0@D, y: 0@D, width: 8@D, height: 8@D },
  Shape { x: 0@D, y: 0@D, width: 8@D, height: 4@D },
]
const FALLS: EntityKind = EntityKind {
  width: 8@D,
  height: 8@D,
  animation: STILL,
  colliders: #[REACH, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: @ONE,
  acceleration: @ONE,
  friction: 0@D,
  gravity: @ONE,
  frame_shapes: 0,
  steady_shapes: 0
}
const STAR: EntityKind = EntityKind {
  width: 8@D,
  height: 8@D,
  animation: STILL,
  colliders: #[Collider { shape: Shape { x: 0@D, y: 0@D, width: 8@D, height: 8@D }, layers: 8, mask: 0 }, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: 0@D,
  acceleration: 0@D,
  friction: 0@D,
  gravity: 0@D
}

let main = () -> u8 => {
  if STAR.frame_shapes != NO_FRAME_SHAPES { return 1 }
  // What it meets is what is shown.
  var seen = STRETCHY.spawn(20@D, 100@D)
  let star = STAR.spawn(45@D, 100@D)
  seen.show_frame_shapes(ROWS, 0)
  if seen.meets(star) { return 2 }
  seen.show_frame_shapes(ROWS, 1)
  if !seen.meets(star) { return 3 }
  seen.show_frame_shapes(ROWS, 2)
  if seen.meets(star) { return 4 }
  // Rows are a frame's, a shape a collider.
  var both = TWO.spawn(20@D, 100@D)
  both.show_frame_shapes(PAIRS, 1)
  if both.kind.colliders[0].shape.width != 2@D || both.kind.colliders[1].shape.width != 30@D { return 5 }

  // A wall the map draws, x 40..48: frame 1 from x 20 reaches 50, into it.
  let empty: [64]@WORD = #[0; 64]
  let starts: [3]@WORD = #[0, 0, 1]
  let tiles: [1]Collider = #[Collider { shape: Shape { x: 0@D, y: 0@D, width: 8@D, height: 8@D }, layers: 1, mask: 0 }]
  let one_band: [2]@WORD = #[0, 1]
  let wall: [1]Collider = #[Collider { shape: Shape { x: 40@D, y: 0@D, width: 8@D, height: 8@D }, layers: 1, mask: 0 }]
  var e = STRETCHY.spawn(20@D, 0@D)
  e.show_frame_shapes(ROWS, 1)
  if e.kind.colliders[0].shape.width != 30@D { return 6 }
  // It walks on, the wall stopping it by its steady shape, and still shows what it showed.
  e.vx = @ONE
  e.use_steady_shapes(ROWS)
  e.move_in_with(empty, 32, 1, starts, tiles, one_band, wall)
  if e.kind.colliders[0].shape.width != 10@D { return 7 }
  e.use_shown_shapes(ROWS)
  if e.x() != 21@D { return 8 }
  if e.kind.colliders[0].shape.width != 30@D || e.shown_row != 1 { return 9 }
  // Its steady shape meets the wall where it would, however far the frame shown reaches.
  e.place(30@D, 0@D)
  e.vx = @ONE
  e.use_steady_shapes(ROWS)
  e.move_in_with(empty, 32, 1, starts, tiles, one_band, wall)
  e.use_shown_shapes(ROWS)
  if e.x() != 30@D { return 10 }

  // A floor the map draws, y 8..16: its feet lifted, it does not sink, and it still stands.
  let floor: [1]Collider = #[Collider { shape: Shape { x: 0@D, y: 8@D, width: 64@D, height: 8@D }, layers: 1, mask: 0 }]
  var f = FALLS.spawn(0@D, 0@D)
  f.show_frame_shapes(STRIDES, 1)
  for _i in 0..<8 {
    f.use_steady_shapes(STRIDES)
    f.move_in_with(empty, 32, 1, starts, tiles, one_band, floor)
    f.use_shown_shapes(STRIDES)
  }
  if f.y() != 0@D || f.vy != 0@D { return 11 }
  if f.kind.colliders[0].shape.height != 4@D { return 12 }

  // An entity that has shown no frame keeps the shapes its kind has.
  var unseen = STRETCHY.spawn(0@D, 0@D)
  unseen.use_steady_shapes(ROWS)
  unseen.use_shown_shapes(ROWS)
  if unseen.kind.colliders[0].shape.width != 10@D { return 13 }

  // The same with a tile for the wall: x 40..48 of a map with no colliders of its own.
  var cells: [64]@WORD = #[0; 64]
  cells[5] = 2
  var t = STRETCHY.spawn(30@D, 0@D)
  t.show_frame_shapes(ROWS, 1)
  t.vx = @ONE
  t.use_steady_shapes(ROWS)
  t.move_in(cells, 32, 1, starts, tiles)
  t.use_shown_shapes(ROWS)
  if t.x() != 30@D { return 14 }
  0
}
`

// A side-on entity lands and jumps, on every runtime alike: falling onto a floor (a map's
// collider, or the map's bottom edge kept in) it is on the floor, and stays so standing; a
// jump leaves the floor at the kind's jump speed and goes up, and none starts in the air; a
// kind with no gravity standing still is on no floor and never jumps.
func TestRun_EntitiesLandAndJump(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	for _, rt := range []struct {
		name string
		repl *strings.Replacer
	}{
		{"genesis", strings.NewReplacer("@RT", "genesis", "@WORD", "u16", "@D", "", "@ONE", "256", "@G", "64", "@J", "1024", "@ZERO", "0")},
		{"sms", strings.NewReplacer("@RT", "sms", "@WORD", "u16", "@D", "", "@ONE", "256", "@G", "64", "@J", "1024", "@ZERO", "0")},
		{"game", strings.NewReplacer("@RT", "game", "@WORD", "u32", "@D", ".0", "@ONE", "1.0", "@G", "0.25", "@J", "4.0", "@ZERO", "0.0")},
	} {
		t.Run(rt.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "main.lyra")
			if err := os.WriteFile(src, []byte(rt.repl.Replace(entityJumpSource)), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, stderr, code := captureRun(t, "run", src); code != 0 {
				t.Errorf("case %d failed; stderr: %s", code, stderr)
			}
		})
	}
}

const entityJumpSource = `import std.@RT.collision.{ Shape, Collider }
import std.@RT.entity.{ Animation, EntityKind }

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0@D, y: 0@D, width: 0@D, height: 0@D }, layers: 0, mask: 0 }
const BODY: Collider = Collider { shape: Shape { x: 0@D, y: 0@D, width: 8@D, height: 8@D }, layers: 0, mask: 1 }
const JUMPER: EntityKind = EntityKind {
  width: 8@D,
  height: 8@D,
  animation: STILL,
  colliders: #[BODY, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: @ONE,
  acceleration: @ONE,
  friction: @ONE,
  gravity: @G,
  jump_speed: @J
}

let main = () -> u8 => {
  // A map 32 cells across and 8 down, 256 × 64 pixels, its tiles carrying nothing.
  let empty: [256]@WORD = #[0; 256]
  let starts: [3]@WORD = #[0, 0, 1]
  let tiles: [1]Collider = #[Collider { shape: Shape { x: 0@D, y: 0@D, width: 8@D, height: 8@D }, layers: 1, mask: 0 }]
  let one_band: [2]@WORD = #[0, 1]
  let floor: [1]Collider = #[Collider { shape: Shape { x: 0@D, y: 40@D, width: 256@D, height: 8@D }, layers: 1, mask: 0 }]
  let nothing: [1]Collider = #[NONE]

  var e = JUMPER.spawn(0@D, 0@D)
  if e.on_floor { return 1 }
  if e.jump() { return 2 }
  for _ in 0..<60 {
    e.push(0@D, 0@D)
    e.move_in_with(empty, 32, 1, starts, tiles, one_band, floor)
  }
  if !e.on_floor || e.y() < 24@D || e.y() > 32@D { return 3 }
  e.push(0@D, 0@D)
  e.move_in_with(empty, 32, 1, starts, tiles, one_band, floor)
  if !e.on_floor { return 4 }
  let stood = e.y()
  if !e.jump() || e.vy != -@J || e.on_floor { return 5 }
  e.push(0@D, 0@D)
  e.move_in_with(empty, 32, 1, starts, tiles, one_band, floor)
  if e.on_floor || e.y() >= stood { return 6 }
  if e.jump() { return 7 }

  var flat = EntityKind { JUMPER | gravity: @ZERO, jump_speed: @ZERO }.spawn(0@D, 0@D)
  flat.move_in_with(empty, 32, 1, starts, tiles, one_band, floor)
  if flat.on_floor || flat.jump() { return 8 }

  var edge = JUMPER.spawn(0@D, 0@D)
  for _ in 0..<80 {
    edge.push(0@D, 0@D)
    edge.move_in_with(empty, 32, 1, starts, tiles, one_band, nothing)
  }
  if !edge.on_floor || edge.y() < 55@D { return 9 }

  // Kept in a world 64 × 48 pixels with no collision: it lands on the bottom edge, and is
  // stopped at the right and left ones.
  var kept = JUMPER.spawn(0@D, 0@D)
  for _ in 0..<80 {
    kept.push(1@D, 0@D)
    kept.move_kept_in(64, 48)
  }
  if !kept.on_floor || kept.y() != 40@D || kept.x() != 56@D || kept.vx != @ZERO { return 10 }
  for _ in 0..<80 {
    kept.push(-1@D, 0@D)
    kept.move_kept_in(64, 48)
  }
  if kept.x() != 0@D || kept.vx != @ZERO { return 11 }
  if !kept.jump() { return 12 }
  kept.push(0@D, 0@D)
  kept.move_kept_in(64, 48)
  if kept.on_floor || kept.y() >= 40@D { return 13 }

  // Solids: a floor 64 wide at y 40 and a wall at x 40 on it, each on the layer the
  // jumper's mask looks for. It lands on the floor and stands there update after update,
  // walks into the wall and stops at it, and jumps from the floor.
  let floor_body = Collider { shape: Shape { x: 0@D, y: 0@D, width: 64@D, height: 8@D }, layers: 1, mask: 0 }
  let wall_body = Collider { shape: Shape { x: 0@D, y: 0@D, width: 8@D, height: 8@D }, layers: 1, mask: 0 }
  let ground = EntityKind { JUMPER | width: 64@D, colliders: #[floor_body, NONE, NONE, NONE] }.spawn(0@D, 40@D)
  let wall = EntityKind { JUMPER | colliders: #[wall_body, NONE, NONE, NONE] }.spawn(40@D, 32@D)
  var walker = JUMPER.spawn(8@D, 0@D)
  for _ in 0..<60 {
    walker.push(0@D, 0@D)
    walker.move_kept_in(256, 256)
    walker.blocked_by(ground)
    walker.blocked_by(wall)
  }
  if !walker.on_floor || walker.y() != 32@D { return 14 }
  for _ in 0..<8 {
    walker.push(0@D, 0@D)
    walker.move_kept_in(256, 256)
    walker.blocked_by(ground)
    walker.blocked_by(wall)
    if !walker.on_floor || walker.y() != 32@D { return 15 }
  }
  for _ in 0..<60 {
    walker.push(1@D, 0@D)
    walker.move_kept_in(256, 256)
    walker.blocked_by(ground)
    walker.blocked_by(wall)
  }
  if walker.x() != 32@D || walker.vx != @ZERO || walker.y() != 32@D { return 16 }
  if !walker.jump() { return 17 }
  walker.push(0@D, 0@D)
  walker.move_kept_in(256, 256)
  walker.blocked_by(ground)
  walker.blocked_by(wall)
  if walker.on_floor || walker.y() >= 32@D { return 18 }

  // A solid that moves: a platform 32 wide at (100, 100). The jumper lands on it, then rides
  // it 20 pixels right, 10 up and 10 down, on its floor all the while.
  let platform_body = Collider { shape: Shape { x: 0@D, y: 0@D, width: 32@D, height: 8@D }, layers: 1, mask: 0 }
  var platform = EntityKind { JUMPER | width: 32@D, gravity: @ZERO, colliders: #[platform_body, NONE, NONE, NONE] }.spawn(100@D, 100@D)
  var rider = JUMPER.spawn(110@D, 0@D)
  for _ in 0..<60 {
    platform.move()
    rider.push(0@D, 0@D)
    rider.move_kept_in(256, 256)
    rider.blocked_by(platform)
  }
  if !rider.on_floor || rider.y() != 92@D || rider.x() != 110@D { return 19 }
  for step in 0..<40 {
    platform.vx = if step < 20 { @ONE } else { @ZERO }
    platform.vy = if step < 20 { @ZERO } else if step < 30 { -@ONE } else { @ONE }
    platform.move()
    rider.push(0@D, 0@D)
    rider.move_kept_in(256, 256)
    rider.blocked_by(platform)
    if !rider.on_floor || rider.y() != platform.y() - 8@D { return 20 }
  }
  if rider.x() != 130@D || rider.y() != 92@D { return 21 }

  // A solid moving left into a still entity pushes it out ahead: they touch after 2 pixels,
  // and 8 more push it 8.
  let block_body = Collider { shape: Shape { x: 0@D, y: 0@D, width: 8@D, height: 8@D }, layers: 1, mask: 0 }
  var pusher = EntityKind { JUMPER | gravity: @ZERO, colliders: #[block_body, NONE, NONE, NONE] }.spawn(70@D, 200@D)
  var pushed = EntityKind { JUMPER | gravity: @ZERO }.spawn(60@D, 200@D)
  for _ in 0..<10 {
    pusher.vx = -@ONE
    pusher.move()
    pushed.push(0@D, 0@D)
    pushed.move_kept_in(256, 256)
    pushed.blocked_by(pusher)
  }
  if pusher.x() != 60@D || pushed.x() != 52@D || pushed.y() != 200@D || pushed.meets(pusher) { return 22 }
  // Unmoved, a solid neither carries nor pushes: the platform still, the rider stays put.
  platform.vx = @ZERO
  platform.vy = @ZERO
  platform.move()
  rider.push(0@D, 0@D)
  rider.move_kept_in(256, 256)
  rider.blocked_by(platform)
  if rider.x() != 130@D || rider.y() != 92@D || !rider.on_floor { return 23 }

  // Squeezed: a solid moving left pushes an entity up to a wall the map draws (x 40..48),
  // where it is not inside the map, then into it, where it is — what a scene's block asks.
  let wall_map: [1]Collider = #[Collider { shape: Shape { x: 40@D, y: 16@D, width: 8@D, height: 16@D }, layers: 1, mask: 0 }]
  var crusher = EntityKind { JUMPER | gravity: @ZERO, colliders: #[block_body, NONE, NONE, NONE] }.spawn(60@D, 20@D)
  var caught = EntityKind { JUMPER | gravity: @ZERO }.spawn(50@D, 20@D)
  for _ in 0..<4 {
    crusher.vx = -@ONE
    crusher.move()
    caught.push(0@D, 0@D)
    caught.move_in_with(empty, 32, 1, starts, tiles, one_band, wall_map)
    caught.blocked_by(crusher)
  }
  if caught.x() != 48@D || caught.in_map_with(empty, 32, 1, starts, tiles, one_band, wall_map) { return 24 }
  for _ in 0..<2 {
    crusher.vx = -@ONE
    crusher.move()
    caught.push(0@D, 0@D)
    caught.move_in_with(empty, 32, 1, starts, tiles, one_band, wall_map)
    caught.blocked_by(crusher)
  }
  if caught.x() != 46@D || !caught.in_map_with(empty, 32, 1, starts, tiles, one_band, wall_map) { return 25 }
  if caught.in_map(empty, 32, 1, starts, tiles) || caught.squeezed { return 26 }
  0
}
`

// An entity follows a path Vega laid out: waiting until started, at its kind's top speed
// between points PATH_STEP apart, and stopping, going round, back and forth, or leaving at
// the end — alike on every runtime.
func TestRun_EntitiesFollowPaths(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	for _, rt := range []struct {
		name string
		repl *strings.Replacer
	}{
		{"genesis", strings.NewReplacer("@RT", "genesis", "@D", "", "@ONE", "256", "@P4", "1024", "@P8", "2048", "@P12", "3072", "@P0", "0", "@ZERO", "0", "@TWO", "512", "@FRAMES", "frames")},
		{"sms", strings.NewReplacer("@RT", "sms", "@D", "", "@ONE", "256", "@P4", "1024", "@P8", "2048", "@P12", "3072", "@P0", "0", "@ZERO", "0", "@TWO", "512", "@FRAMES", "frames")},
		{"game", strings.NewReplacer("@RT", "game", "@D", ".0", "@ONE", "1.0", "@P4", "4.0", "@P8", "8.0", "@P12", "12.0", "@P0", "0.0", "@ZERO", "0.0", "@TWO", "2.0", "@FRAMES", "updates")},
	} {
		t.Run(rt.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "main.lyra")
			if err := os.WriteFile(src, []byte(rt.repl.Replace(entityPathSource)), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, stderr, code := captureRun(t, "run", src); code != 0 {
				t.Errorf("case %d failed; stderr: %s", code, stderr)
			}
		})
	}
}

const entityPathSource = `import std.@RT.collision.{ Shape, Collider }
import std.@RT.entity.{ Animation, EntityKind, Path, PathPoint, PathWait }
import std.@RT.entity

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0@D, y: 0@D, width: 0@D, height: 0@D }, layers: 0, mask: 0 }
const FLIER: EntityKind = EntityKind {
  width: 8@D,
  height: 8@D,
  animation: STILL,
  colliders: #[NONE, NONE, NONE, NONE],
  collider_count: 0,
  max_speed: @ONE,
  acceleration: @ONE,
  friction: @ONE,
  gravity: @ZERO
}

// Across 12 pixels; out 4 and back; down 8; and a diagonal step.
const POINTS: [12]PathPoint = #[
  PathPoint { x: @P0, y: @P0 }, PathPoint { x: @P4, y: @P0 }, PathPoint { x: @P8, y: @P0 }, PathPoint { x: @P12, y: @P0 },
  PathPoint { x: @P0, y: @P0 }, PathPoint { x: @P4, y: @P0 }, PathPoint { x: @P0, y: @P0 },
  PathPoint { x: @P0, y: @P0 }, PathPoint { x: @P0, y: @P4 }, PathPoint { x: @P0, y: @P8 },
  PathPoint { x: @P0, y: @P0 }, PathPoint { x: @P4, y: @P4 },
]

// No pauses; and one at 4 pixels for 3 updates, and at the start for 2.
const NO_WAITS: [1]PathWait = #[PathWait { at: @P0, @FRAMES: 0 }]
const WAITS: [2]PathWait = #[PathWait { at: @P0, @FRAMES: 2 }, PathWait { at: @P4, @FRAMES: 3 }]

let main = () -> u8 => {
  // Stops: waits until started, then a pixel an update, and stays at the end.
  var e = FLIER.spawn(10@D, 20@D)
  e.give_path(Path { first: 0, count: 4, end: entity.PATH_STOP })
  if e.path_state != entity.PATH_WAITING { return 1 }
  e.follow_path(POINTS, NO_WAITS)
  if e.x() != 10@D { return 2 }
  e.start_path()
  for _ in 0..<3 { e.follow_path(POINTS, NO_WAITS) }
  if e.x() != 13@D || e.y() != 20@D || e.path_finished() { return 3 }
  for _ in 0..<20 { e.follow_path(POINTS, NO_WAITS) }
  if e.x() != 22@D || !e.path_finished() || e.path_laps != 1 { return 4 }

  // Loops: round to the start and on.
  var l = FLIER.spawn(0@D, 0@D)
  l.give_path(Path { first: 4, count: 3, end: entity.PATH_LOOP })
  l.start_path()
  for _ in 0..<8 { l.follow_path(POINTS, NO_WAITS) }
  if l.x() != 0@D || l.path_laps != 1 || l.path_finished() { return 5 }
  for _ in 0..<2 { l.follow_path(POINTS, NO_WAITS) }
  if l.x() != 2@D { return 6 }

  // Back and forth: out along it, back along it, and out again.
  var b = FLIER.spawn(0@D, 0@D)
  b.give_path(Path { first: 0, count: 3, end: entity.PATH_BACK_AND_FORTH })
  b.start_path()
  for _ in 0..<10 { b.follow_path(POINTS, NO_WAITS) }
  if b.x() != 6@D || !b.path_back { return 7 }
  for _ in 0..<7 { b.follow_path(POINTS, NO_WAITS) }
  if b.x() != 1@D || b.path_back || b.path_laps != 2 { return 8 }

  // Leaves: on down at its speed past the end.
  var d = FLIER.spawn(0@D, 0@D)
  d.give_path(Path { first: 7, count: 3, end: entity.PATH_LEAVE })
  d.start_path()
  for _ in 0..<8 { d.follow_path(POINTS, NO_WAITS) }
  if d.y() != 8@D || !d.path_finished() || d.vy != @ONE || d.vx != @ZERO { return 9 }
  for _ in 0..<4 { d.follow_path(POINTS, NO_WAITS) }
  if d.y() != 12@D || d.x() != 0@D { return 10 }

  // Between points, as far along as it is.
  var s = FLIER.spawn(0@D, 0@D)
  s.give_path(Path { first: 10, count: 2, end: entity.PATH_STOP })
  s.start_path()
  s.follow_path(POINTS, NO_WAITS)
  s.follow_path(POINTS, NO_WAITS)
  if s.x() != 2@D || s.y() != 2@D || s.vx != @ONE { return 11 }

  // One point is no path.
  var n = FLIER.spawn(5@D, 5@D)
  n.give_path(Path { first: 0, count: 1, end: entity.PATH_STOP })
  n.start_path()
  n.follow_path(POINTS, NO_WAITS)
  if n.path_state != entity.PATH_NONE || n.x() != 5@D { return 12 }

  // A path's own speed, two pixels an update, over its kind's one.
  var f = FLIER.spawn(0@D, 0@D)
  f.give_path(Path { first: 0, count: 4, end: entity.PATH_STOP, speed: @TWO })
  f.start_path()
  for _ in 0..<3 { f.follow_path(POINTS, NO_WAITS) }
  if f.x() != 6@D { return 13 }

  // Pauses: two updates at the start, then on, stopping at 4 for three, then on again.
  var w = FLIER.spawn(0@D, 0@D)
  w.give_path(Path { first: 0, count: 4, end: entity.PATH_STOP, wait_first: 0, wait_count: 2 })
  w.start_path()
  for _ in 0..<2 { w.follow_path(POINTS, WAITS) }
  if w.x() != 0@D { return 14 }
  for _ in 0..<4 { w.follow_path(POINTS, WAITS) }
  if w.x() != 4@D || w.path_wait != 3 { return 15 }
  for _ in 0..<3 { w.follow_path(POINTS, WAITS) }
  if w.x() != 4@D || w.vx != @ZERO { return 16 }
  w.follow_path(POINTS, WAITS)
  if w.x() != 5@D { return 17 }

  // Stopped: off its path, put elsewhere, it stays there.
  w.stop_path()
  w.place(100@D, 100@D)
  w.follow_path(POINTS, WAITS)
  if w.x() != 100@D || w.path_state != entity.PATH_NONE { return 18 }
  0
}
`

// A pool of entities: made waiting, brought into play by spawn_at — still, from its kind's
// start — up to its size, taken out by despawn, and what is out of play meets nothing,
// moves with move_all not at all and follows no path — alike on every runtime.
func TestRun_EntityPools(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	for _, rt := range []struct {
		name string
		repl *strings.Replacer
	}{
		{"genesis", strings.NewReplacer("@RT", "genesis", "@D", "", "@ONE", "256", "@ZERO", "0")},
		{"sms", strings.NewReplacer("@RT", "sms", "@D", "", "@ONE", "256", "@ZERO", "0")},
		{"game", strings.NewReplacer("@RT", "game", "@D", ".0", "@ONE", "1.0", "@ZERO", "0.0")},
	} {
		t.Run(rt.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "main.lyra")
			if err := os.WriteFile(src, []byte(rt.repl.Replace(entityPoolSource)), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, stderr, code := captureRun(t, "run", src); code != 0 {
				t.Errorf("case %d failed; stderr: %s", code, stderr)
			}
		})
	}
}

const entityPoolSource = `import std.@RT.collision.{ Shape, Collider }
import std.@RT.entity.{ Animation, EntityKind, Entity }
import std.@RT.entity

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0@D, y: 0@D, width: 0@D, height: 0@D }, layers: 0, mask: 0 }
const BOX: Collider = Collider { shape: Shape { x: 0@D, y: 0@D, width: 8@D, height: 8@D }, layers: 1, mask: 1 }
const SHOT: EntityKind = EntityKind {
  width: 8@D,
  height: 8@D,
  animation: STILL,
  colliders: #[BOX, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: @ONE,
  acceleration: @ONE,
  friction: @ONE,
  gravity: @ZERO
}

let main = () -> u8 => {
  var shots: [3]Entity = #[SHOT.waiting(); 3]
  if shots.in_play() != 0 { return 1 }
  // Waiting at the origin, as a target there is: it meets nothing.
  let target = SHOT.spawn(0@D, 0@D)
  if shots[0].meets(target) || target.meets(shots[0]) { return 2 }
  if shots.spawn_at(10@D, 20@D) != 0 || shots.spawn_at(30@D, 20@D) != 1 { return 3 }
  if shots.in_play() != 2 || shots[1].x() != 30@D || shots[1].tick != 0 { return 4 }
  shots[0].vy = -@ONE
  shots[0].tick = 7
  shots.move_all()
  if shots[0].y() != 19@D || shots[1].y() != 20@D || shots[2].y() != 0@D { return 5 }
  // Full: one more has no place.
  if shots.spawn_at(50@D, 0@D) != 2 || shots.spawn_at(70@D, 0@D) != -1 { return 6 }
  // Out of play: meets nothing, moved by nothing, and its place taken by the next.
  shots[0].despawn()
  if shots.in_play() != 2 || shots[0].vy != @ZERO { return 7 }
  let near = SHOT.spawn(10@D, 19@D)
  if shots[0].meets(near) { return 8 }
  if shots.spawn_at(90@D, 5@D) != 0 || shots[0].x() != 90@D || shots[0].tick != 0 || shots[0].vy != @ZERO { return 9 }
  0
}
`

// Entities drawn through a game's art (Art): an animation's frame by the game's steps, an
// entity drawn where the camera shows it and not off the screen nor out of play, its
// colliders by frame, a pool played once through and let go, and one off the screen let go
// — alike on the Genesis and the modern runtime. (The Master System's `art` reaches its
// video chip through the camera, which a program on the host cannot build; Vega's checks
// build it for the Z80.)
func TestRun_EntitiesDrawThroughArt(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	for _, rt := range []struct {
		name string
		repl *strings.Replacer
	}{
		{"genesis", strings.NewReplacer("@RT", "genesis", "@D", "", "@W", "u16", "@P", "i16", "@ONE", "256", "@ZERO", "0", "@EXTRA", ", _angle, _size", "@CAMERA", "Camera { world_width: 1000, world_height: 1000 }", "@ROW", "0")},
		{"game", strings.NewReplacer("@RT", "game", "@D", ".0", "@W", "i64", "@P", "f32", "@ONE", "1.0", "@ZERO", "0.0", "@EXTRA", ", _angle, _scale", "@CAMERA", "Camera { world_width: 1000.0, world_height: 1000.0, view_width: 320.0, view_height: 224.0 }", "@ROW", "0")},
	} {
		t.Run(rt.name, func(t *testing.T) {
			// std.game links SDL3; the Genesis half does not.
			if rt.name == "game" {
				if err := command(t, "pkg-config", "--exists", "sdl3").Run(); err != nil {
					t.Skip("no SDL3")
				}
			}
			src := filepath.Join(t.TempDir(), "main.lyra")
			if err := os.WriteFile(src, []byte(rt.repl.Replace(entityArtSource)), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, stderr, code := captureRun(t, "run", src); code != 0 {
				t.Errorf("case %d failed; stderr: %s", code, stderr)
			}
		})
	}
}

const entityArtSource = `import std.@RT.collision.{ Shape, Collider }
import std.@RT.entity.{ Animation, EntityKind, Entity }
import std.@RT.art.{ Step, Art }
import std.@RT.art
import std.@RT.camera.{ Camera }
import std.@RT.entity

// Two steps: frame 5 for 2, frame 6 for 3; and the shapes by frame, a collider a row.
const STEPS: [2]Step = #[Step { frame: 5, ticks: 2 }, Step { frame: 6, ticks: 3 }]
const SHAPES: [7]Shape = #[
  Shape { x: 0@D, y: 0@D, width: 1@D, height: 1@D }, Shape { x: 0@D, y: 0@D, width: 1@D, height: 1@D },
  Shape { x: 0@D, y: 0@D, width: 1@D, height: 1@D }, Shape { x: 0@D, y: 0@D, width: 1@D, height: 1@D },
  Shape { x: 0@D, y: 0@D, width: 1@D, height: 1@D }, Shape { x: 0@D, y: 0@D, width: 5@D, height: 5@D },
  Shape { x: 0@D, y: 0@D, width: 6@D, height: 6@D },
]
const BLINK: Animation = Animation { sprite: 1, first: 0, count: 2, total: 5, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0@D, y: 0@D, width: 0@D, height: 0@D }, layers: 0, mask: 0 }
const BOX: Collider = Collider { shape: Shape { x: 0@D, y: 0@D, width: 8@D, height: 8@D }, layers: 1, mask: 1 }
const THING: EntityKind = EntityKind {
  width: 8@D,
  height: 8@D,
  animation: BLINK,
  colliders: #[BOX, NONE, NONE, NONE],
  collider_count: 1,
  max_speed: @ONE,
  acceleration: @ONE,
  friction: @ONE,
  gravity: @ZERO,
  frame_shapes: @ROW
}

// What was drawn: how many frames, and the last one's sprite, frame and place.
var drawn: i64 = 0
var last_sprite: @W = 0
var last_frame: @W = 0
var last_x: @P = @ZERO

data Fake = Fake

impl Art for Fake {
  step = pure (self, i) => STEPS[i]
  draw_frame = (self, sprite, x, _y, frame, _mirrored@EXTRA) => {
    drawn += 1
    last_sprite = sprite
    last_frame = frame
    last_x = x
  }
  frame_shape = pure (self, i) => SHAPES[i]
}

let main = () -> u8 => {
  if BLINK.frame_in(Fake, 0) != 5 || BLINK.frame_in(Fake, 2) != 6 || BLINK.frame_in(Fake, 9) != 6 { return 1 }
  if BLINK.finished(4) || !BLINK.finished(5) { return 2 }
  let view = @CAMERA
  var e = THING.spawn(30@D, 40@D)
  e.draw_with(Fake, view)
  if drawn != 1 || last_sprite != 1 || last_frame != 5 || last_x != 30@D || e.tick != 1 || !e.drawn { return 3 }
  // Its collider the shown frame's: frame 5's row is the shape 5 wide.
  if e.kind.colliders[0].shape.width != 5@D { return 4 }
  e.draw_with(Fake, view)
  e.draw_with(Fake, view)
  if last_frame != 6 || e.kind.colliders[0].shape.width != 6@D { return 5 }
  // Off the screen, or out of play: not drawn.
  var far = THING.spawn(900@D, 900@D)
  far.draw_with(Fake, view)
  if drawn != 3 { return 6 }
  e.despawn()
  e.draw_with(Fake, view)
  if drawn != 3 { return 7 }
  // A pool played once through and let go; and one off the screen let go.
  var puffs: [2]Entity = #[THING.waiting(); 2]
  let _ = puffs.spawn_at(10@D, 10@D)
  for _ in 0..<5 { puffs.play_out_with(Fake, view) }
  if puffs.in_play() != 1 { return 8 }
  puffs.play_out_with(Fake, view)
  if puffs.in_play() != 0 { return 9 }
  let _ = puffs.spawn_at(10@D, 10@D)
  let _ = puffs.spawn_at(900@D, 10@D)
  puffs.despawn_off_screen(view)
  if puffs.in_play() != 1 || !puffs[0].alive { return 10 }
  0
}
`

// On the modern runtime std.game.art draws an entity at its angle and size, one grown past
// its box while partly on the screen, and one with a parallax of its own where its speed
// puts it.
func TestRun_ArtDrawsGrownTurnedAndParallax(t *testing.T) {
	t.Parallel()
	if err := command(t, "pkg-config", "--exists", "sdl3").Run(); err != nil {
		t.Skip("no SDL3")
	}
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	src := filepath.Join(t.TempDir(), "main.lyra")
	if err := os.WriteFile(src, []byte(artModernSource), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := captureRun(t, "run", src); code != 0 {
		t.Errorf("case %d failed; stderr: %s", code, stderr)
	}
}

const artModernSource = `import std.game.collision.{ Shape, Collider }
import std.game.entity.{ Animation, EntityKind, Entity }
import std.game.art.{ Step, Art, NO_SHAPE }
import std.game.art
import std.game.camera.{ Camera }

const STEPS: [1]Step = #[Step { frame: 0, ticks: 1 }]
const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0.0, y: 0.0, width: 0.0, height: 0.0 }, layers: 0, mask: 0 }
const THING: EntityKind = EntityKind {
  width: 10.0,
  height: 10.0,
  animation: STILL,
  colliders: #[NONE, NONE, NONE, NONE],
  collider_count: 0,
  max_speed: 1.0,
  acceleration: 1.0,
  friction: 1.0,
  gravity: 0.0
}

var drawn: i64 = 0
var last_x: f32 = 0.0
var last_angle: f32 = 0.0
var last_scale: f32 = 0.0

data Fake = Fake

impl Art for Fake {
  step = pure (self, i) => STEPS[i]
  draw_frame = (self, _sprite, x, _y, _frame, _mirrored, angle, scale) => {
    drawn += 1
    last_x = x
    last_angle = angle
    last_scale = scale
  }
  frame_shape = pure (self, _i) => NO_SHAPE
}

let main = () -> u8 => {
  let view = Camera { world_width: 1000.0, world_height: 1000.0, view_width: 320.0, view_height: 224.0, x: 100.0 }
  // At its angle and size.
  var e = THING.spawn(150.0, 50.0)
  e.angle = 90.0
  e.scale = 2.0
  e.draw_with(Fake, view)
  if drawn != 1 || last_x < 49.5 || last_x > 50.5 || last_angle < 89.5 || last_scale < 1.5 { return 1 }
  // Its box just off the left edge, grown twice: its picture reaches onto the screen.
  var big = THING.spawn(89.0, 50.0)
  big.scale = 2.0
  big.draw_with(Fake, view)
  if drawn != 2 { return 2 }
  var small = THING.spawn(89.0, 50.0)
  small.draw_with(Fake, view)
  if drawn != 2 { return 3 }
  // Half the camera's speed: at x 150, shown at 150 - 100 / 2.
  var far = THING.spawn(150.0, 50.0)
  far.parallax_x = 0.5
  far.draw_with(Fake, view)
  if drawn != 3 || last_x < 99.5 || last_x > 100.5 { return 4 }
  0
}
`

// A console kind's reach lets meets pass over a pair far apart without placing a collider —
// and never changes an answer: a pair whose reaches touch is placed and tested as before,
// mirrored ones mirror their reach, and a kind with none (NO_REACH) is always placed.
func TestRun_EntitiesMeetByReach(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	for _, rt := range []string{"genesis", "sms"} {
		t.Run(rt, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "main.lyra")
			if err := os.WriteFile(src, []byte(strings.ReplaceAll(entityReachSource, "@RT", rt)), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, stderr, code := captureRun(t, "run", src); code != 0 {
				t.Errorf("case %d failed; stderr: %s", code, stderr)
			}
		})
	}
}

const entityReachSource = `import std.@RT.collision.{ Shape, Collider }
import std.@RT.entity.{ Animation, EntityKind, NO_COLLIDER, NO_REACH }

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
// A collider on the right half of a 16-wide sprite, and its reach saying so.
const RIGHT: Collider = Collider { shape: Shape { x: 8, y: 0, width: 8, height: 8 }, layers: 1, mask: 1 }
const REACHING: EntityKind = EntityKind {
  width: 16,
  height: 8,
  animation: STILL,
  colliders: #[RIGHT, NO_COLLIDER, NO_COLLIDER, NO_COLLIDER],
  collider_count: 1,
  max_speed: 0,
  acceleration: 0,
  friction: 0,
  gravity: 0,
  reach: Shape { x: 8, y: 0, width: 8, height: 8 }
}
let main = () -> u8 => {
  let unreached = EntityKind { REACHING | reach: NO_REACH }
  let a = REACHING.spawn(0, 0)
  // Colliders at 8..16 and 12..20 meet; at 8..16 and -4..4, or far off, do not.
  if !a.meets(REACHING.spawn(4, 0)) { return 1 }
  if a.meets(REACHING.spawn(-12, 0)) || a.meets(REACHING.spawn(100, 0)) { return 2 }
  // Mirrored, its collider is at 0..8: the reach mirrors with it — it meets one at 4..12,
  // and not one at 12..20, which it would unmirrored.
  var m = REACHING.spawn(0, 0)
  m.mirrored = true
  if !m.meets(REACHING.spawn(-4, 0)) { return 3 }
  // One at 0..8 is inside it, and wholly outside the reach unmirrored: the reach must turn.
  if !m.meets(REACHING.spawn(-8, 0)) { return 6 }
  if m.meets(REACHING.spawn(4, 0)) { return 4 }
  // No reach: the same answers, every pair placed.
  let u = unreached.spawn(0, 0)
  if !u.meets(unreached.spawn(4, 0)) || u.meets(unreached.spawn(-12, 0)) { return 5 }
  0
}
`

// TestRun_EntitiesWalkWhereACutsceneSays is `walk_to` on the Genesis's and the modern
// runtime's entities: the kind's top speed an axis at a time to the point, never past it,
// facing left going left and keeping its facing going straight down, its speed left at none;
// a speed of its own; and a pixel a frame for a kind with no top speed.
func TestRun_EntitiesWalkWhereACutsceneSays(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	for _, rt := range []struct {
		name string
		repl *strings.Replacer
	}{
		{"genesis", strings.NewReplacer("@RT", "genesis", "@D", "", "@TOP", "512", "@NONE", "0", "@FOUR", "1024")},
		{"game", strings.NewReplacer("@RT", "game", "@D", ".0", "@TOP", "2.0", "@NONE", "0.0", "@FOUR", "4.0")},
	} {
		t.Run(rt.name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "main.lyra")
			if err := os.WriteFile(src, []byte(rt.repl.Replace(entityWalkSource)), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, stderr, code := captureRun(t, "run", src); code != 0 {
				t.Errorf("case %d failed; stderr: %s", code, stderr)
			}
		})
	}
}

const entityWalkSource = `import std.@RT.collision.{ Shape, Collider }
import std.@RT.entity.{ Animation, EntityKind }

const STILL: Animation = Animation { sprite: 0, first: 0, count: 1, total: 1, looping: false }
const NONE: Collider = Collider { shape: Shape { x: 0@D, y: 0@D, width: 0@D, height: 0@D }, layers: 0, mask: 0 }
const WALKER: EntityKind = EntityKind {
  width: 8@D,
  height: 8@D,
  animation: STILL,
  colliders: #[NONE, NONE, NONE, NONE],
  collider_count: 0,
  max_speed: @TOP,
  acceleration: @TOP,
  friction: @TOP,
  gravity: @NONE
}
let main = () -> u8 => {
  // Two pixels a frame left and one down to (5, 21): there on the third, not past it.
  var e = WALKER.spawn(10@D, 20@D)
  e.vx = @TOP
  if e.walk_to(5@D, 21@D) { return 1 }
  if e.x() != 8@D || e.y() != 21@D || !e.mirrored || e.vx != @NONE { return 2 }
  if e.walk_to(5@D, 21@D) { return 3 }
  if !e.walk_to(5@D, 21@D) || e.x() != 5@D { return 4 }
  // Straight down at its own speed: four pixels a frame, still facing left.
  if e.walk_to(5@D, 29@D, @FOUR) || e.y() != 25@D || !e.mirrored { return 5 }
  // Right: facing right again.
  let _ = e.walk_to(9@D, 29@D, @FOUR)
  if e.x() != 9@D || e.mirrored { return 6 }
  // No top speed: a pixel a frame.
  let still = EntityKind { WALKER | max_speed: @NONE }
  var s = still.spawn(0@D, 0@D)
  let _ = s.walk_to(3@D, 0@D)
  if s.x() != 1@D { return 7 }
  0
}
`
