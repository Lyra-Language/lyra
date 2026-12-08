package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// std.ecs: entities spawned, despawned and their slots given out again with a new
// generation, so a stale entity is neither alive nor found in a store; a store's values
// replaced, removed from the middle and the end (the last moving into the hole), and a slot
// past every store's `places`; `join` walking whichever store is smaller and `join3` each of
// its three, writing a store while a join walks it; and a string component, which a removal
// must keep counted. Then 5,000 seeded operations against a model kept in plain arrays,
// every entity's value compared after each.
func TestRun_EcsStoresFollowTheirEntities(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	setenv(t, "LYRA_STD", root)
	dir := t.TempDir()
	src := filepath.Join(dir, "main.lyra")
	if err := os.WriteFile(src, []byte(ecsProgram), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := captureRun(t, "run", src)
	if code != 0 {
		t.Fatalf("exit %d\nstderr: %s", code, stderr)
	}
	want := strings.TrimSpace(`
spawned 0 1 2 alive true
joined 11 2 33
smaller first: 0 2
other smaller: 0 2
three: 2:cee
three by second: 2:cee
three by third: 2:cee
despawned true again false
reused 1 gen 1 stale false found false new false
names cee ay len 2
removed last true len 1 names cee
far false 5
model ok
`)
	if got := strings.TrimSpace(stdout); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

const ecsProgram = `import std.ecs.{ Entities, Entity, Store, NO_ENTITY }

struct World {
  entities: Entities,
  places: Store<f64>,
  speeds: Store<f64>,
  names: Store<string>,
}

let main = () -> void => {
  var w = World {
    entities: Entities.new(),
    places: Store.new(),
    speeds: Store.new(),
    names: Store.new(),
  }
  let a = w.entities.spawn()
  let b = w.entities.spawn()
  let c = w.entities.spawn()
  println("spawned ${a.index} ${b.index} ${c.index} alive ${w.entities.is_alive(b)}")
  w.places.insert(a, 1.0)
  w.places.insert(b, 2.0)
  w.places.insert(c, 3.0)
  w.speeds.insert(c, 30.0)
  w.speeds.insert(a, 10.0)
  for (_, p, s) in w.places.join(w.speeds) {
    w.places.values[p] = w.places.values[p] + w.speeds.values[s]
  }
  println("joined ${w.places.get(a).unwrap_or(0.0)} ${w.places.get(b).unwrap_or(0.0)} ${w.places.get(c).unwrap_or(0.0)}")

  // speeds is the smaller either way round, so it is walked, and the places stay paired
  var seen: []i64 = []
  for (e, s, p) in w.speeds.join(w.places) {
    if w.speeds.owners[s] == e && w.places.owners[p] == e { seen.push(e.index) }
  }
  println("smaller first:${sorted_indices(seen)}")
  seen = []
  for (e, p, s) in w.places.join(w.speeds) {
    if w.speeds.owners[s] == e && w.places.owners[p] == e { seen.push(e.index) }
  }
  println("other smaller:${sorted_indices(seen)}")

  w.names.insert(c, "cee")
  for (e, _, _, n) in w.names.join3(w.places, w.speeds) { println("three: ${e.index}:${w.names.values[n]}") }
  for (e, _, n, _) in w.places.join3(w.names, w.speeds) { println("three by second: ${e.index}:${w.names.values[n]}") }
  for (e, _, _, n) in w.places.join3(w.speeds, w.names) { println("three by third: ${e.index}:${w.names.values[n]}") }

  let first = w.entities.despawn(b)
  w.places.remove(b)
  println("despawned ${first} again ${w.entities.despawn(b)}")
  let d = w.entities.spawn()
  println("reused ${d.index} gen ${d.generation} stale ${w.entities.is_alive(b)} found ${w.places.has(b)} new ${w.places.has(d)}")

  w.names.insert(a, "ay")
  w.names.remove(c)
  w.names.insert(c, "cee")
  w.names.remove(a)
  w.names.insert(a, "ay")
  println("names ${w.names.get(c).unwrap_or("?")} ${w.names.get(a).unwrap_or("?")} len ${w.names.len()}")
  println("removed last ${w.names.remove(a) && !w.names.has(a)} len ${w.names.len()} names ${w.names.get(c).unwrap_or("?")}")

  let far = Entity { index: 1000, generation: 0 }
  println("far ${w.places.has(far) || w.places.has(NO_ENTITY)} ${w.places.entity_at(99).index + w.entities.len() + 3}")

  println(model_check())
}

// The indices a join met, sorted, so the test reads the set and not the order.
let sorted_indices = pure (seen: []i64) -> string => {
  var xs = [...seen]
  xs.sort()
  var out = ""
  for x in xs { out = "${out} ${x}" }
  out
}

// Seeded spawns, despawns, inserts and removes against plain arrays indexed by spawn order.
let model_check = pure () -> string => {
  var rng = Rng.seeded(7)
  var es = Entities.new()
  var store: Store<i64> = Store.new()
  var spawned: []Entity = []
  var alive: []bool = []
  var value: []i64 = []
  var has: []bool = []
  for step in 0..<5000 {
    let op = rng.below(10)
    if op < 3 || spawned.len() == 0 {
      spawned.push(es.spawn())
      alive.push(true)
      value.push(0)
      has.push(false)
    } else {
      let k = rng.below(spawned.len())
      let e = spawned[k]
      if op < 5 {
        let was = alive[k]
        if es.despawn(e) != was { return "step ${step}: despawn said otherwise" }
        if was { store.remove(e) }
        alive[k] = false
        has[k] = false
      } else if op < 8 {
        if alive[k] {
          store.insert(e, step)
          value[k] = step
          has[k] = true
        }
      } else {
        if store.remove(e) != has[k] { return "step ${step}: remove said otherwise" }
        has[k] = false
      }
    }
    var held = 0
    for k in 0..<spawned.len() {
      let e = spawned[k]
      if es.is_alive(e) != alive[k] { return "step ${step}: entity ${k} alive wrong" }
      if store.get(e) != (if has[k] { Some(value[k]) } else { None }) {
        return "step ${step}: entity ${k} value wrong"
      }
      if has[k] { held += 1 }
    }
    if store.len() != held { return "step ${step}: len ${store.len()} not ${held}" }
    for (e, p) in store.each() {
      if store.place_of(e) != p { return "step ${step}: place of ${e.index} wrong" }
    }
  }
  "model ok"
}
`
