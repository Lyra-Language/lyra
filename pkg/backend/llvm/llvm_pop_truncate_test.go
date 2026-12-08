package llvm

import (
	"strings"
	"testing"
)

// `xs.pop()` and `xs.truncate(n)` (12/08): a `[]T` shrinking with its buffer kept. pop moves
// the last element out into `Some` (`None` when empty, the array untouched); truncate
// releases the tail and keeps the first n (n past the length keeps all, negative traps).

func TestExec_PopAndTruncateShrinkAnArray(t *testing.T) {
	t.Parallel()
	src := `
let main = () -> void => {
  var xs: []i64 = [1, 2, 3, 4]
  let a = xs.pop().unwrap_or(-1)
  xs.truncate(10)
  let kept = xs.len()
  xs.truncate(1)
  let b = xs.pop().unwrap_or(-1)
  let c = xs.pop().unwrap_or(-1)
  xs.push(7)
  print("${a} ${kept} ${b} ${c} ${xs.len()} ${xs[0]}")
}
`
	got := buildAndRunWithPrelude(t, src, "")
	if want := "4 3 1 -1 1 7"; strings.TrimSpace(got) != want {
		t.Errorf("got %q; want %q", strings.TrimSpace(got), want)
	}
}

// **Managed elements are moved and released, never leaked or freed twice**: a popped string
// kept, one discarded, one bound past a `while let`, the tail truncate drops, a popped value
// held in another array, and an aggregate holding a string. Run under ASan (and LeakSanitizer
// on Linux): a pop that retained would leak, one that released what it returned would fault.
func TestExec_PopAndTruncateOwnManagedElements(t *testing.T) {
	t.Parallel()
	src := `
module main
struct Named { name: string, n: i64 }

let main = () -> u8 => {
  var ss: []string = []
  for i in 0..<20 { ss.push("value ${i}") }
  let kept = ss.pop()
  let _ = ss.pop()
  ss.truncate(5)
  var moved: []string = []
  while let Some(s) = ss.pop() { moved.push(s ++ "!") }
  var held: []string = []
  held.push(moved.pop().unwrap_or("?"))
  var ns: []Named = [Named { name: "a" ++ "b", n: 1 }, Named { name: "c" ++ "d", n: 2 }]
  let last = ns.pop()
  ns.truncate(0)
  var empty: []string = []
  let none = empty.pop()
  let ok = kept == Some("value 19") &&
    ss.len() == 0 &&
    moved.len() == 4 &&
    moved[0] == "value 4!" &&
    held[0] == "value 0!" &&
    last == Some(Named { name: "cd", n: 2 }) &&
    ns.len() == 0 &&
    none == None
  if ok { 3 } else { 1 }
}
`
	if got := buildAndRunASanWithPrelude(t, src); got != 3 {
		t.Errorf("under ASan: exited %d; want 3", got)
	}
}

// A negative length traps, as `[v; n]` and `reserve` do.
func TestExec_TruncateToANegativeLengthTraps(t *testing.T) {
	t.Parallel()
	src := `
let main = () -> void => {
  var xs: []i64 = [1, 2]
  let n = xs.len() - 5
  xs.truncate(n)
  print("unreached")
}
`
	got, code := buildAndRunCapture(t, src)
	if code == 0 || strings.Contains(got, "unreached") {
		t.Errorf("truncate(-3) ran on: exit %d, output %q", code, got)
	}
}

// **`truncate` on an integer is still narrowing**: the two share a name, told apart by the
// receiver, and the integer's is dispatched by name before the array methods.
func TestExec_TruncateOnAnIntegerStillNarrows(t *testing.T) {
	t.Parallel()
	src := `
let main = () -> void => {
  let n: i32 = 300
  var xs: []i32 = [n, n]
  xs.truncate(1)
  print("${n.truncate::<u8>()} ${xs.len()}")
}
`
	got, _ := buildAndRunCapture(t, src)
	if want := "44 1"; strings.TrimSpace(got) != want {
		t.Errorf("got %q; want %q", strings.TrimSpace(got), want)
	}
}

// **`noalloc` permits both**: neither allocates. Both write through the receiver, so a
// `let` binding is refused, and through a `mut` parameter they are a write `pure` refuses.
func TestCheck_PopAndTruncateAreNoallocWrites(t *testing.T) {
	t.Parallel()
	const ok = `
module main
let shrink = det noalloc (xs: mut []i64) -> i64 => { xs.truncate(2); xs.pop().unwrap_or(0) }
let main = () -> void => { var a: []i64 = [1, 2, 3]; let _ = shrink(a) }
`
	if diags := checkWithPrelude(t, ok); len(diags) != 0 {
		t.Errorf("pop and truncate allocate nothing, so `noalloc` must permit them; got %v", diags)
	}
	for _, call := range []string{"xs.truncate(1)", "let _ = xs.pop()"} {
		immutable := "module main\nlet main = () -> void => { let xs: []i64 = [1, 2]; " + call + " }\n"
		diags := checkWithPrelude(t, immutable)
		if len(diags) == 0 || !strings.Contains(diags[0], "deeply immutable") {
			t.Errorf("%s on a `let` must be refused as interior mutation; got %v", call, diags)
		}
		impure := "module main\nlet f = pure (xs: mut []i64) -> void => { " + call + " }\nlet main = () -> void => { var a: []i64 = [1]; f(a) }\n"
		if diags := checkWithPrelude(t, impure); len(diags) == 0 {
			t.Errorf("%s through a `mut` parameter is a write `pure` must refuse", call)
		}
	}
}
