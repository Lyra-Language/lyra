package llvm

import "testing"

// std.ecs with a managed component, under ASan (and LeakSanitizer on Linux): a store's
// `remove` moves its last value into the hole and truncates, so the value taken is released
// once and the moved one stays alive; a stale entity finds nothing; despawned slots come back.
func TestExec_EcsStoreReleasesRemovedValues(t *testing.T) {
	t.Parallel()
	src := `
module main
import std.ecs.{ Entities, Entity, Store }

let main = () -> u8 => {
  var es = Entities.new()
  var names: Store<string> = Store.new()
  var all: []Entity = []
  for i in 0..<40 {
    let e = es.spawn()
    names.insert(e, "name ${i}")
    all.push(e)
  }
  for i in 0..<40 {
    if i % 3 == 0 {
      es.despawn(all[i])
      names.remove(all[i])
    }
  }
  names.insert(all[1], "renamed")
  let again = es.spawn()
  names.insert(again, "again")
  var joined = 0
  for (_, k) in names.each() { if names.values[k].len() > 0 { joined += 1 } }
  let ok = names.len() == 27 &&
    es.len() == 27 &&
    names.get(all[1]) == Some("renamed") &&
    names.get(all[2]) == Some("name 2") &&
    names.get(all[0]) == None &&
    names.get(again) == Some("again") &&
    joined == 27
  if ok { 3 } else { 1 }
}
`
	if got := buildAndRunASanWithPrelude(t, src); got != 3 {
		t.Errorf("under ASan: exited %d; want 3", got)
	}
}
