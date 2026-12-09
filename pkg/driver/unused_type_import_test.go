package driver_test

import (
	"strings"
	"testing"
)

// typeLib declares a type with methods, and `maker` hands out a value of it, so a file can
// call those methods without ever writing the type's name — squad's `import path.{ Reach }`
// beside nothing but `r.reaches(m, h)` on what `battle` returned.
const typeLib = `module lib
pub struct Reach { n: i64 }
impl Reach {
  pub let reaches = pure (self, k: i64) -> bool => k <= self.n
}
pub let twice = pure (self: i64) -> i64 => self * 2
pub let helper = pure () -> i64 => 1
pub trait Never { pure nope: (Self) -> i64 }
`

const typeMaker = `module maker
import lib.{ Reach }
pub let make = pure () -> Reach => Reach { n: 3 }
`

// **A type whose methods the file calls is used** (12/09). A method call needs its module
// imported in some form, and here the listed type is that import's only name — so it is
// what lets `make().reaches(2)` compile, and deleting it on the warning's advice was
// "Reach has no field or method reaches" (lyra-E001) at every call.
func TestUnusedImports_ATypeWhoseMethodsAreCalledIsUsed(t *testing.T) {
	got := unusedImports(t, map[string]string{
		"lib.lyra":   typeLib,
		"maker.lyra": typeMaker,
		"main.lyra": `module main
import lib.{ Reach }
import maker.{ make }
let main = () -> void => println(make().reaches(2))
`,
	})
	if len(got) != 0 {
		t.Errorf("got %v; want none — deleting that import breaks the method calls", got)
	}
}

// Sparing the receiver's type spares that name only: an unused name beside it still warns,
// plainly, since the type keeps the module in reach without it.
func TestUnusedImports_ATypeWhoseMethodsAreCalledSparesOnlyItself(t *testing.T) {
	got := unusedImports(t, map[string]string{
		"lib.lyra":   typeLib,
		"maker.lyra": typeMaker,
		"main.lyra": `module main
import lib.{ Reach, helper }
import maker.{ make }
let main = () -> void => println(make().reaches(2))
`,
	})
	if len(got) != 1 || got[0] != `imported name "helper" is never used` {
		t.Errorf("got %v; want exactly helper reported as never used", got)
	}
}

// **The negative cases**: a type and a trait listed and never called on are still unused.
func TestUnusedImports_ATypeOrTraitNeverCalledOnStillWarns(t *testing.T) {
	got := unusedImports(t, map[string]string{
		"lib.lyra":   typeLib,
		"maker.lyra": typeMaker,
		"main.lyra": `module main
import lib.{ Reach, Never }
import maker.{ make }
let main = () -> void => {
  let r = make()
  println("made")
}
`,
	})
	joined := strings.Join(got, "; ")
	if len(got) != 2 || !strings.Contains(joined, `imported name "Reach" is never used`) ||
		!strings.Contains(joined, `imported name "Never" is never used`) {
		t.Errorf("got %v; want Reach and Never reported as never used", got)
	}
}

// **The list as the module's only reach, through a name the call does not name.** `1.twice()`
// is a method on `i64`, not on anything listed, so `helper` is unused — but deleting the
// line takes `lib` out of reach and the call with it. The warning stays, and says to keep
// the module.
func TestUnusedImports_TheOnlyReachToACalledModuleSaysToKeepIt(t *testing.T) {
	got := unusedImports(t, map[string]string{
		"lib.lyra": typeLib,
		"main.lyra": `module main
import lib.{ helper }
let main = () -> void => println(1.twice())
`,
	})
	if len(got) != 1 || !strings.Contains(got[0], `"helper" is never used`) ||
		!strings.Contains(got[0], "write `import lib`") {
		t.Errorf("got %v; want helper reported with advice to write `import lib`", got)
	}
}
