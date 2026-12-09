# Lyra Language Semantics

The reference for Lyra's semantics as implemented. Compiler internals live in `lyra/CLAUDE.md` and the package `README.md`s; the reasoning behind decisions is in `lyra/COMPLETED.md`.

**Contents**

1. [Types and Literals](#1-types-and-literals) — primitives, literal checking, ranges, nominal types and aliases
2. [Operators and Assignment](#2-operators-and-assignment) — bitwise, overflow, compound and tuple assignment, overloading
3. [Collections and Strings](#3-collections-and-strings) — arrays, sorting, strings, HashMap, JSON, lazy sequences
4. [Traits, Generics and Dispatch](#4-traits-generics-and-dispatch) — supertraits, defaults, UFCS, `impl` blocks, Show, type arguments
5. [Effects](#5-effects)
6. [Modules and Documentation](#6-modules-and-documentation)
7. [I/O and Runtime Builtins](#7-io-and-runtime-builtins) — console, files, args, terminal, randomness, float math, clock
8. [FFI and Unsafe](#8-ffi-and-unsafe) — raw pointers, `nullptr`, unions, aggregates, `@must_release`, `@symbol`

**Builtin vs. prelude rule:** anything expressible in Lyra goes in the prelude (`std/prelude/*.lyra`); a compiler builtin exists only for what is genuinely primitive (libc, argv, libm, allocation).

---

## 1. Types and Literals

### Primitives

| Kind | Types | Notes |
|---|---|---|
| Signed int | `i8` `i16` `i32` `i64` `i128` | no platform `int`/`uint`; untyped int literal defaults to `i64` |
| Unsigned int | `u8` `u16` `u32` `u64` `u128` | |
| Float | `f16` `f32` `f64` | no bare `float`; untyped float literal defaults to `f64` |
| Fixed point | `fixed<I, F>` | signed; `I` integer bits (the sign among them) and `F` fractional bits; see [Fixed point](#fixed-point) |
| Other | `bool`, `string`, `rune` | `rune` is a Unicode code point (i32) |
| Internal | `never`, `untyped_int`, `untyped_signed_int`, `untyped_float` | no syntax |

- **`never`** is the bottom type, the result of `panic(msg)`: assignable to every type, so `match m { Some(v) => v, None => panic("…") }` works. `panic` is EffectNone (legal in `pure`/`det`/`noalloc`). **A function that never returns fits any return type**, its parameters the same: `(_: string) => panic("…")` is a `(string) -> never` and stands wherever a `(string) -> Ev` is wanted — a callback that must not be called.
- **A trap** — `panic`, or a failed runtime check (overflow, an index, a constraint…) — writes one line to stderr and exits 101. The line ends with where it happened, the innermost expression's `file:line:col`, and an index out of bounds also names the index and the length: `lyra: array index out of bounds (index 5, length 3) at app.lyra:4:14`. The file is as the compiler was given it — except in a cartridge, which names it from the root its module path places it beneath (`std/genesis/sprites.lyra`, a game's `main.lyra`), so a ROM is the same wherever it was built. **Inside a `@track_caller` function a trap names where that function was called** (§ `@track_caller`), so `m.unwrap()` on a `None`, `xs.take(-1)` or `x.clamp(9, 1)` names the program's line, not the standard library's; in any other function, the trap's own line.
- **`i128`/`u128`** lower natively (LLVM `i128`): checked arithmetic, `match`, comparisons, conversions; division and `%%` via compiler-rt; `print` via `lyra_i128_to_str`. A literal's magnitude lives in a `big.Int` on the node (nil if it fits 64 bits) and stays untyped where both could hold it. Folding is arbitrary-precision (`ast.FoldBigExpr`; `FoldIntExpr` returns ok=false rather than wrapping). Value-range analysis leaves 128-bit (and `u64`) values untracked.
- **Literals of both signs share a type** wherever values must agree — an array's elements,
  `if`/`match` branches — at the signed kind: `[-1, 2]`, `if c { -1 } else { 2 }`. **Inside
  what holds them too** (09/29): `[(-1, 0), (1, 0)]`, `[[-1], [1]]`, tuple branches join
  element by element (anonymous tuples of one length, arrays; fixed arrays of one size).
- **`==`/`!=` on floats warns** (`lyra-W008`), except a bare name compared with itself: `x != x` is exact and true for NaN alone, so it is the NaN test and draws nothing.
- **An integer literal beside a float is a float**, whether the float is typed (`x < 1`, `x + 1`) or a literal (`5 < 5.0`, `5 == 5.0`, `5 * 2.5`), in every operator; a context still narrows the pair (`let f: f32 = 5 * 2.5`). A *typed* integer against a float is refused (`n < 2.0`; convert with `f64(n)`).
- **Float narrowing is allowed and rounds to nearest** (`f32(x)`), as integer narrowing truncates (`u8(x)`). Refused: a compile-time constant that would become infinity (`f32(1.0e40)`). Precision loss is never an error.
- **`u8(x)` truncates and says nothing of whether that was meant**; `x.truncate()`, `x.saturate()` and `x.narrow()` (§ Overflow) each say what becomes of a value the target can't hold.

### Struct literals and record update

**A struct may have no fields** (10/29): `struct Marker {}`, built as `Marker {}` — a marker type implementing a trait, which had to be `data Marker = Marker` before. It takes no space: an array of them holds nothing but its length, and every two are equal.

`P { base | f: v }` is a copy of `base` with the listed fields replaced; `{ base | f: v }` is the anonymous form. **The base is any postfix expression** — a name, a call (`Duration { Duration.zero() | days: 1 }`), a field, an index, or a parenthesized expression for anything else; an operator needs those parentheses, since `|` is also bitwise or and only a postfix base keeps the two readings apart. The base must have the literal's type, each update must name one of its fields (no field is added), and a kept managed field is a copy with its own reference. A literal gives each field one value, and a struct pattern names each field once (`lyra-E075`). There is no `...base` spread in a struct literal: `...` is an array literal's element (`lyra-E068`).

**A default — a field's (`zone: Zone = THIRDS`) or a parameter's (`by: i64 = SCALE`) — is read
where it is declared**: it may name its module's constants and private values, which the
code it is filled into need not import or see, and no name at that site shadows it. A
literal or call that leaves the field or argument out is the same as one writing the value
the declaration names.

**Call arguments are positional**, and a defaulted parameter can be left out only from the
end. There are no named arguments — `greet("Ada", greeting: "Hi")` is **`lyra-E088`** at the
argument, and so is a bare `_` (`add(1, _)`; there is no partial application — write a
lambda). The one named argument in the language is `@link`'s `pkg:`, an attribute's.

### Literals must fit

A literal that cannot hold its value is a compile error **in every position, floats included**: match arm `300` on a `u8`, range-pattern bounds, `Some(300)` for `Maybe<u8>`, a `type` constraint, a return-position `() -> u8 => 300`, and each arm of an `if` or `match` whose value has the type (`let x: u8 = if c { 300 } else { 2 }`), an operand's arms included (`x + if c { 300 } else { 2 }` on a `u8` `x`, and `d += 300` on a `u8` name) (`lyra-E048` for patterns). Grace: an exclusive range end is a position, so `0..<256` on `u8` is legal, `0..<257` is not.

### Fixed point

`fixed<I, F>` is a signed binary-scaled number: `I` integer bits, the sign among them, and `F` fractional bits, so a `fixed<8, 8>` runs from -128 to 127.99609375 in steps of 1/256. It is its storage integer at run time, and exists for what has no floating point. (Decimal money has a better answer: `type Cents = i64`.)

- **The bits add up to 8, 16, 32 or 64**, each at least 1; any other format is `lyra-E055`. No format is unsigned. A 64-bit format's multiply and divide take a 128-bit integer, so a console refuses them (`lyra-E096`); the rest of what it does is its 64-bit integer's. A console warns of a format emulated as its storage integer is.
- **A literal adopts the format, and a literal is all that does.** `let v: fixed<8, 8> = 1.5` and `v + 1` take their format from the context; an integer literal is a whole value. A typed integer or float beside one is refused, as `fixed<8, 8> + fixed<24, 8>` is: convert. A literal rounds to the nearest stored value, a half going up (`0.1` is `26/256`), and one past the format is refused, as any literal is.
- **`+`, `-`, unary `-`, `%` and `%%` are the storage integer's and trap as it does.** Bitwise and shift operators are refused.
- **A `*` multiplies at twice the width, rounds to the nearest stored value with a half going up, and traps if that doesn't fit; a `/` truncates toward zero** as integer `/` does, traps on zero, and on a quotient that doesn't fit. The format doesn't change. `wrapping_add`/`_sub`/`_mul`, `saturating_add`/`_sub`/`_mul` and `checked_add`/`_sub`/`_mul`/`_div` work as on integers (no `rotate_*`, no `checked_rem*`).
- **Comparison is exact**, so `==` draws no `lyra-W008`, and `<=>` orders one. A fixed value is matched by a guard: a literal or range pattern is refused, its written value being one it may only round to. There's no range of them (`a..<b`): walk an integer and convert it.
- **Conversions name the target, `fixed<I, F>(x)`**, written with no space before the `<`: `fixed` stays an ordinary name in an expression, and `fixed < 8` a comparison. From an integer (traps if the value doesn't fit); from a float, rounding to nearest with a half up (traps past the format, and on NaN); from another format, rounding to nearest (traps if rounding carries past the top). A conversion to fewer integer bits is refused: `.narrow`, `.saturate` or `.truncate` say what should happen, and they convert between formats. `f64(v)` and `f32(v)` convert out. `i16(v)` is refused.
- **`.floor()`, `.ceil()`, `.round()` answer the storage integer** (an `i16` for a `fixed<8, 8>`, which holds every whole part), the last with a half going up. `.to_bits()` reads the stored integer and `fixed<8, 8>.from_bits(n)` makes a value from one, `n` being exactly that integer. `.min`, `.max`, `.clamp`, `.abs`, `.is_negative`, `.show()` and a `where t: Ord`, `Add`… bound reach a format through impls the driver generates for each one written.
- **Printing shows the exact decimal**, to the last digit the format has (`1.5`, `0.1015625`), with a `.0` on a whole value as a float has.

### Ranges

| Operator | Direction | End |
|---|---|---|
| `..<` | ascending | exclusive |
| `..<=` | ascending | inclusive |
| `..>` | descending | exclusive |
| `..>=` | descending | inclusive |

- **Direction is the operator's, never the bounds'**: `5..<1` is an empty ascending range.
- Step: `0..<10:2`, a **magnitude**. Negative literal step is an error; a non-positive step known only at run time traps (`lyra: range step must be positive`). A comprehension with a degenerate step yields an empty array.
- `for-in` **terminates at the type's edge**: `0..<=hi` with `hi` at the type max visits max and exits; a large step cannot leap an exclusive end.
- **A loop variable over literal bounds is an `i64`**, as `let n = 5` is (09/29; it was left untyped, so `t = i` took `t`'s width — which the backend, counting at i64, did not honour: a `u8` could hold 299). **Its type may be written**: `for i: u16 in 0..<100`. Literal bounds narrow to it and must fit (`for b: u8 in 0..<300` is refused), the loop counts at that width (`for b: u8 in 250..<=255` stops at 255), a typed bound must already be that type, and the type must be an integer. Over an array the written type must be the element's. **The same rule types the two-name form's element and a comprehension clause** (10/29): `for i, b: u8 in bytes`, `[i: u8 in 0..<10 | i]`. The two-name form's index is always an `i64`, so a type on it is refused (`for i: u8, b in …`).
- **A loop's element may be taken apart** by a tuple or a struct pattern, alone or after an index: `for (k, v) in entries`, `for { x, y } in points` (10/29), `for i, { x, y: w } in points`. Only an irrefutable pattern belongs there; a loop has nowhere to send an element that fails to match.
- As a match pattern or `type` constraint a range is a set: `..>`/`..>=` there are `lyra-E034`.
- **A range pattern on a `rune` is written in runes** (`'0'..<='9'`), and numeric bounds
  there are refused: `48..<=57` is the same set with its meaning removed, so the scrutinee's
  type decides how its patterns are spelled. An open bound names the type's own edge and so
  has no units to be wrong in.
- **A string pattern is read as its literal is**, escapes and all: `"\\"` matches the one
  backslash, `"\n"` the newline, and `"\x41"` is `"A"` — so an arm after an equal one spelled
  differently is unreachable (`lyra-W021`). An escape a literal refuses is refused here too.
- **A pattern may name alternatives with `|`** — `1 | 2 | 3`, `"get" | "post"`,
  `'a'..<='f' | 'A'..<='F'`, `Pencil | Eraser`, `Some(_) | None`, `(0, _) | (_, 0)`,
  `{ x: 0 } | { y: 0 }`, `[] | [_]` — matching when any of them does, and counting as all of
  them for exhaustiveness (`true | false` covers `bool`). **At any depth**: `Some(1 | 2)`,
  `(1 | 2, _)`, `{ x: 1 | 2 }`, `[1 | 2, ...rest]`; and in every position a pattern may test,
  `if let Some(0) | None = m` among them.
  - **An alternative tests; it does not bind** (`lyra-E090`). `Some(x) | None` raises a rule
    every language with or-patterns states explicitly (Rust requires every alternative to bind
    the same names at the same types) and nothing has needed it. A name on the whole alternation
    is fine, since it binds whichever matched: `w @ Some(_) | None`. A bare name or `_` is no
    alternative, as `x | 1` is the bitwise expression's spelling and `_ | 1` is `_`.
  - **A payload written without parentheses ends at the `|`**: `Some 1 | None` is two
    alternatives, and `Some(1 | 2)` is how a payload holds an alternation.
  - An alternation covers what any alternative covers for `lyra-W021`, so `Pencil | Eraser =>
    …, Eraser => …` warns. A plain `let` refuses one (`lyra-E077`), even one that covers its
    type, since it binds nothing.
  - `|` is also the bitwise operator; position tells them apart, so `match a | b { 3 | 7 => … }`
    is a bitor scrutinee matched against an alternation, and `(LOW | HIGH)` is an expression
    until a `=>` follows it.

### Nominal types (`type`) and aliases (`alias`)

**`type` declares a new type; `alias` names an existing one.** `type Meters = f64` is a
distinct type stored as an `f64`, and does not mix with other `f64`s; `alias Grid =
[][]bool` is another spelling of `[][]bool`, interchangeable with it everywhere. The
keywords were `newtype` and `type` until 10/08 and were swapped so the safe meaning gets
the plain word: a reader who takes `type` for an alias is corrected by a compile error, and
nobody can read `alias` as nominal. Older text calls a nominal type a *newtype*.

**An alias** takes no `<…>` list, so its body can mention no type variable (`lyra-E031`),
and it may not lead back to itself. It is the type it names for every purpose — ownership,
method receivers and overloading included (see "Calling on a receiver").

**A nominal type**, `type Meters = f64`, gives nominal identity to a **structural** base: scalars, `string`, arrays, raw pointers, function types. `lyra-E041` refuses a `struct`, `data`, named tuple or anonymous tuple (suggest `tuple Rgb(u8, u8, u8)`).

- **Constructor:** `Cents(150)` or juxtaposed `Cents 150` (same node); lowers to its operand. Generic: `Boxed(5)` is `Boxed<i64>`, `Boxed::<u8>(200)` binds explicitly. Malformed forms: `lyra-E044`.
- **Into (`lyra-E046`):** an untyped literal converts implicitly (`let c: Cents = 150`, `let xs: []Percent = [10, 20]`); a typed value needs the constructor. An array literal/repeat written in place — or an `if`/`match`/block every branch of which is one — converts implicitly (a typed *binding* holding one does not). A lambda literal converts implicitly to a function-type `type`, including in argument position; its parameters are elaborated from the base and the signature checked. Scalar/string operations (`x + y`, `a ++ b`) still need the constructor.
- **Out (`lyra-E047`):** always explicit — base name where it has one (`i64(c)`, `string(e)`, `bool(f)`; these exist only for this, no stringification/truthiness), else `base(v)`. `base` strips exactly one layer; nominal→nominal has no path. Conversions look through a nominal type (`u8(cents)` = `u8(plain_i64)`). `base` is a builtin resolved after scope (a user binding shadows it); later passes recognise it via `TypeTable.IsBaseReadout`, never by spelling.
- **Constraints** (`range(...)`, `step(...)`, `pattern(...)`) are checked wherever the type flows and through the constructor (`lyra-E023`). `values(...)` is `lyra-E045`. `step` measures from the range start (`range(5..<=95), step(10)` accepts 15, refuses 10: `lyra-E053`). Unprovable values trap at construction (`lyra: value violates its type's constraint`); only unsettled sites pay a compare.
- **Transparent to the base's methods** (builtins and prelude `self:` functions), tried after every other rung, so the type's own method wins. A function-type `type` is callable (`h(5)`) in every position.
- **Except** `wrapping_*`/`saturating_*`/`checked_*` (`lyra-E043`): use an operator impl or convert to the base. Float `floor`/`ceil`/`round` stay transparent. `println(c)` is refused — write `impl Show for Cents`.

### Data constructors

- **`data` declares a type only where a capitalized name follows it on the same line** (11/03): `data Port = Control | Status`, with spaces or tabs between the two. Anywhere else it is an ordinary name, including at the start of a statement: `data(1)`, `data.f()`, `data = 4`. So `data` and the type's name cannot be split across lines.
- **Applied with call syntax, to exactly its payload**: `Rect(3, 4)`, `Some(5)`. A wrong count is refused (`Two(1)` for `Two(i64, i64)`; unchecked until 09/28, when the extra value was dropped and the missing one never built). A nullary constructor is written bare: `None`, not `None()`.
- **Or juxtaposed, to one atomic operand**: `Some 42`, `Err -1`, `Ok x` are `Some(42)`, `Err(-1)`, `Ok(x)` (the same node). A negated operand is taken too, so `Empty - 1` is `Empty(-1)`, not a subtraction, even with a `Sub` impl on the data type. Written with a space on both sides of the `-` it reads as one (11/13): on a constructor with no payload, where only the subtraction can have been meant, it is one error pointing at `(Empty) - 1`; on one with a payload (`Some - 1`, a `type`'s `Cents - 1`), which compiles, it is **`lyra-W033`**, naming both `Some(-1)` and `(Some) - 1`. `Err -1`, the `-` against its operand, is quiet.
- **A constructor with a payload, written bare, is a function**: `xs.map(Width)`, `on_change: Width`, `let make = Pair` — `(i64) -> Ev` for `Width(i64)`, a parameter per payload field. It is the lambda `(p0) => Width(p0)`, typed as one: by its context (`[1, 2].map(Some)` is a `[]Maybe<i64>`), or with none by the declaration (`let make = Width`). A generic one with no context is `lyra-E073`. It is not a value of its type: `let e: Ev = Width` is refused.
- **A construction must be settled where it is written** (`lyra-E073`): `let r = Ok(5)` says nothing of `e`, so it needs an annotation, a parameter or return type, or a turbofish — `Ok::<i64, string>(5)`, which binds every parameter outright, checks the payload against them and narrows a literal to them. A later use does not settle the binding (as `let m = None` never did); until 09/28 the applied form failed in the backend. **Branches that each solve part settle together**: `if c { Ok(5) } else { Err("x") }` is a `Result<i64, string>` with no annotation, as is a `match` whose arms do the same — and the `i64` still yields to a later context (`-> Result<u8, string>` narrows the `5`). A branch that never falls through contributes nothing; two that disagree settle nothing. The same holds inside other constructions, at any depth: `if c { Some(Ok(1)) } else { Some(Err("x")) }` is a `Maybe<Result<i64, string>>`.
- **A variant may be a record**: `data Shape = Square { side: i64 } | Rect { w: i64, h: i64 } | Dot`. Its payload is the anonymous struct `{ side: i64 }`, so it is built with a struct literal under its name — `Square { side: 3 }`, which is `Square({ side: 3 })` — and matched with a struct pattern, `Square { side } =>`, `Rect { w: 0, h } =>`, which is `Square({ side })`. Fields are written in any order and matched by name, generic records (`data Box<t> = Wrap { value: t }`) solve as a generic struct does, and a record update of one (`Square { s | side: 4 }`) is refused: its base would be the variant, which is no type. Built and matched since 10/30; until then both type-checked and the backend refused them.
- **A `void` payload is applied to nothing**: `Ok()` builds a `Result<void, e>` — Lyra has no unit value, and `()` is the empty tuple, not void. The same for a type variable in any constructor (`Some()` is a `Maybe<void>`, `Wrap()` a `Box<void>`) and for a declared `void` field (`data Step = Done(void) | …`, written `Done()`). It matches as `Ok()` or `Ok(_)`, binds nothing, and `check(x)?` over one needs nothing to receive it. A void payload takes no space: the variant is its tag alone. **A `void` field beside others takes none either** — `Checkable(bool, e)`, a struct's `ev: e` or a tuple's element at `e = void`, written with a void value (`Checkable(b, f(b))`, `f` returning `e`) — and two compare equal (until 10/27 such a payload was invalid IR). **A void value goes where a value goes** (11/01): at `e = void` a generic body binds one (`Pressable(ev) =>`, `let v = f()`, `let v = r?`, `let v = m ?? d`), passes it, returns it, captures it and holds it in an array, whose elements take no space and whose length counts them — so `Node<void>` is `ui`'s tree that raises nothing, and `button("Go", nothing())` raises its nothing. It matches `Ok(v)` too. There is still no literal: a void value comes from a call of a void function, or a parameter.

### Regex literals

`r"…"` is one engine everywhere: a DFA compiled **at compile time** (RE2 discipline, O(n), no backtracking/allocation; flattened tables + one shared driver).

- Used as a `type`'s `pattern(...)` argument or as a **pattern against a string** at any depth — an arm (`w @ r"^[a-z]+$" => …`), a tuple element, a struct field, an array element, a payload (`Some(r"a.*")`). It matches the whole string. Regex arms never make a match exhaustive.
- `lyra-E054`: lookbehind or DFA past `regex.MaxTableStates`. As a value (`let re = r"…"`) it is `lyra-E052`.
- There is no `regex` type: `(re: regex)` declares a type variable.

### Allocation flavor (`shared`, `stack`, `weak`)

**A flavor is written at the use, never at the declaration.** `shared struct Node { … }`
does not parse. `shared` goes on a field, a parameter, a binding's annotation, an array
element or a type argument — so one `Node` may be shared in one place and plain in another,
and the type itself has no opinion.

The difference is what a second name gets. A plain aggregate is an inline value and
**copies**; a `shared` one is a reference-counted box and **aliases**:

```lyra
var a = Counter { n: 0 }
var b = a                       // a copy: writing through b leaves a at 0
var s: shared Counter = Counter { n: 0 }
var t: shared Counter = s       // the same object: writing through t is visible in s
```

Everything else follows from that:

- **A type that contains itself needs one** — `struct Node { next: Node }` is `lyra-E014`,
  unbounded size — **unless the cycle already passes through an array**, which is a box:
  `struct Tree { children: []Tree }` is fine as written. So `shared` is for a single
  recursive child, not a list of them. `weak T` breaks the size cycle the same way and
  takes only the weak half of the refcount, which is how a cycle avoids leaking.
- **Two names that must see one value need one.** If a write through one has to be visible
  through the other, they have to be the same object.
- **Nothing else does.** A scalar, a small struct, a value with one owner, a value being
  returned — a refcount is a cost, and copying two `i64`s is not.

**Flavor is not part of a type's identity** — the type check ignores it, so `Node` and
`shared Node` unify — and a mismatch is reported by a separate check, `lyra-E018`.

- **A binding inherits, a parameter cannot.** `let p: Node = s` takes a `shared` value and
  unboxes it, because the binding has no representation of its own to conflict with; a
  function is compiled once and its parameter has exactly one, so there is nothing to
  inherit from at a call and a crossing there is refused. **Inheritance runs one way
  today**: `shared` into a plain annotation unboxes, and a plain binding into a `shared`
  annotation does not box — it fails in the backend (todo.md).
- **Two positions stay polymorphic and are never refused**: a **construction written in
  place** (including an `if` or `match` whose arms are all constructions), which has no
  flavor of its own and takes the position's, and a **generic parameter**, which takes
  whatever the instantiation binds. `f(Node { … })` is always legal; `let n = Node { … }`
  followed by `f(n)` may not be.
- **So pick a flavor at each boundary and keep it.** In a recursive tree, once one edge is
  `shared` every reference to that node type wants to be — `examples/collector/ast.lyra`
  writes `shared Expr`, `shared Pattern` and `shared TypeNode` everywhere for that reason,
  and the uniformity was forced by E018 rather than chosen.

Every position that stores a value reports the crossing — an annotated binding, a
reassignment, an interior write, an argument, a return, a struct field, a data
constructor's payload, an array element, a tuple element.

---

## 2. Operators and Assignment

### Operands

**Operands are evaluated once each, left to right, as written.** That covers a call's arguments, the elements of a tuple or array, and a literal's fields, whatever order the type declares them in: `P { y: f(), x: g() }` calls `f` first, and a field's place in memory is the declaration's business alone. A record update's base comes first, and the fields it keeps are read straight after it, so a later field reassigning what the base came from doesn't change them. A filled-in default comes after everything written. A place's index is evaluated before the value assigned to it; tuple assignment is the exception, below. **The place itself is found last**, so an assignment writes to whatever its path names once both have run: where `shrink` reassigns `g`, `g[0] = shrink()` and `g[shrink()] = 9` write into the new array, and an index out of range traps after the value has run, against that array.

**A copy taken before a later operand changes it warns `lyra-W032`** (11/11). In `(s, proceed(s, then))` with `proceed` taking `s` as `mut`, the tuple's `s` is read first, so it holds `s` as it was and the call's work is not in it. The same holds for a call's arguments, an array, a constructor and a struct literal, and for a field against the whole (`(s.n, bump(s))`, `(s, nudge(s.at))`), but not for two fields that part. Said only where the earlier operand is a place on its own taken by value: a `mut` or `ref` argument lends the storage and sees the write, and `s.n + 1` is a value computed then. Bind the call first: `let work = proceed(s, then)`, then `(s, work)`.

**An `if`, a `match` and an `unsafe` block are operands** wherever a value is, on either side of an operator: `1 + if c { 2 } else { 3 }`, `"n=" ++ match n { … }`, `held | match name { … }`, `x == if c { 1 } else { 2 }`, `ok && match m { … }`. Each ends at its `}` and is an atom from there, so `1 + if c { 2 } else { 3 } * 4` multiplies the `if`'s value, as it would a call's. At the start of a statement the line still ends it: `if c { … }` with `-1` on the next line is two statements.

### Bitwise

`&`, `|`, `~` (**xor** — `^` is pointer syntax), `<<`, `>>`, prefix `~` (complement), plus compound forms. Integers only.

- Precedence is not C's: bitwise binds **tighter than comparison** (`flags & MASK == 0` does what it reads as) and looser than arithmetic; shifts bind above addition.
- An out-of-range shift amount **traps**. A shift's count is typed independently; the **target's** signedness picks the shift (`u8` 200 `>>= 1` is 100).

### Overflow

Integer `+ - * /` **trap** on overflow. Explicit alternatives, builtin on every concrete width, all `pure noalloc`:

| Family | Methods | Result |
|---|---|---|
| `wrapping_*` | `add` `sub` `mul` | modular two's complement |
| `saturating_*` | `add` `sub` `mul` | clamped |
| `checked_*` | `add` `sub` `mul` `div` `rem` `rem_floor` | `Maybe<T>`; `div`, `rem` and `rem_floor` are `None` on a zero divisor and on `INT_MIN ÷ -1` |
| `rotate_*` | `left` `right` | the bits that leave one end arrive at the other; the amount is **modulo the width**, so `rotate_right(0)` and `rotate_right(32)` on a `u32` are both the identity. Bit-level, so signedness does not enter (LLVM `fshl`/`fshr`) |

`checked_rem` is `%` and `checked_rem_floor` is `%%` — see the two remainders below.

**Narrowing has three names**, on any integer, each saying what becomes of a value the target can't hold:

| Method | A value that doesn't fit |
|---|---|
| `x.truncate()` | keeps the low bits, as `u8(x)` does |
| `x.saturate()` | answers the target's nearest value |
| `x.narrow()` | traps; the check is dropped where the value is proven to fit |

The target is a turbofish or the context: `x.narrow::<u8>()`, `let b: u8 = x.narrow()`, and an argument, a return or an assignment; nothing is `lyra-E095`, as a target that holds every value of the receiver is (write the conversion), as is a float receiver (round it first). A receiver may be a `type` over an integer, and a fixed value narrowing to another format.
`INT_MIN % -1` answers `None` although its mathematical value is 0: the name means "the
operation the operator would have refused, as a value", and `%` traps there.

### The two remainders

`%` is the **truncated** remainder and `%%` the **floored** one:

| | `11 % -3` | `11 %% -3` | `-11 % 3` | `-11 %% 3` |
|---|---|---|---|---|
| | `2` | `-1` | `-2` | `1` |

- `%` takes the sign of the **dividend** and is the partner of this language's truncating
  `/`, so `a == (a / b) * b + (a % b)` holds. It is what C, Go and Rust spell `%`.
- `%%` takes the sign of the **divisor**. It is what Python spells `%`. For unsigned
  operands the two are identical.
- The names follow: `checked_rem`/`rem_operator` for `%`, `checked_rem_floor`/
  `rem_floor_operator` for `%%`. Until 09/17 the grammar called `%` `mod_operator` and
  `%%` `remainder_operator`, which was backwards from every language that uses those two
  words; the rules were renamed rather than documented.
- Only `%` is overloadable, because `(_%%_)` is not a spellable method name
  (`std/prelude/math.lyra`).

### Places

A place is what `=` writes and `&` addresses: a binding, a field `p.x`, an element `xs[i]`, a tuple position `p.0`, or a deref `p^`, and any path of those (`b.t.1`, `xs[i].0`). A tuple position obeys a field's rules — the root must allow interior mutation, and the value must fit the element's type.

A root allows interior mutation when it is a `var` (also reassignable) or a `let mut` (not); a plain `let` allows neither. `var mut` says nothing `var` does not, and warns `lyra-W030`.

**Parameter modes.** A bare parameter and `own` are by value (`own` transfers ownership). `mut` is a mutable borrow **on every type, scalars included**: the parameter is the caller's storage, so `n = n + 1`, `n += 1` or `&mut n` in the callee reaches the caller's `n` (`types.IsByRefParam`). The argument must be a mutable place — a `var`, or a field/element of one; a literal, a temporary or a `let` is `lyra-E001`; inside a closure a captured binding is not one either, since the closure holds a copy, so passing it to a `mut` parameter (`replace(s, k)`, `c.bump()` on a `self: mut` method) is `lyra-E024`, as assigning it is (until 11/13 it was accepted, and a callee assigning a managed field freed the caller's) — and a write through a `mut` parameter is an effect `pure` refuses in the function that writes; a *caller* pays for it by its argument (§ 5). `ref` is a read-only borrow, by reference except on a scalar, where it is the value; `own`/`ref` on a scalar are inert (`lyra-W010`). A `mut` scalar is what an in-out C pointer wraps as: `checkbox(label, open)` over ImGui's `bool *`. **A large aggregate taken bare warns `lyra-W031`** (10/30): 256 bytes or more — a struct, a fixed array, a `data` or union type — is copied at every call, and a bare parameter is read-only already, so `ref` costs nothing but the copy. Not said where `ref` would not compile or not be safe: a function used as a value, a nested lambda, a generator or `async` function, an extern, a size depending on a type variable. **A function with a by-reference parameter cannot be a value** (`lyra-E082`): a call through a function value passes every argument by value, so a nested lambda with one, or a named function with one referenced other than as a callee (`apply(inc, n)`), is refused — the latter segfaulted before 09/28. **An `own` parameter is refused the same way**, on anything but a scalar: the call keeps its argument and the callee would release it too. A nested lambda with one may be bound to a name and called by it; wrapping is the way to pass it, `apply((s) => keep(s), t)`.

**A mode goes only on a parameter** (`lyra-E093`). A borrow lasts for the call that lent it, so nothing that outlives the call can hold one, and everywhere else a value is owned already. Refused: a return type (`-> ref T`, `-> mut T`, `-> own T`, a function type's too), a local, a global, a field, a payload, a tuple or array element, a generic argument, a pointee, an alias. A return hands its value to the caller, and an array, a string or a `shared` value isn't copied to do it. To write into a place from elsewhere, pass it to a `mut` parameter; a field that refers to a single value rather than holding a copy is `shared`.

**A function value's parameter takes no mode** (`lyra-E094`): `g: (mut i64) -> void`, in a parameter, a field, a binding or an alias, because a call through a function value passes every argument by value. A trait method's and an `extern`'s own signatures keep theirs (`(mut Self, own string) -> void`), but not a function type inside one.

**A `mut` argument is exclusive by place.** `mut` and `ref` parameters point into the caller's storage, so within one call, no other `mut` or `ref` argument may reach the place a `mut` argument names (`lyra-E001`). Places overlap when one path is a prefix of the other (`s` and `s.a`, or `s.a` twice) and not when they part at a field or tuple position: `f(s.music, s.chip)` is two slots, as disjoint as two variables. Two elements `xs[i]`/`xs[j]` always overlap (an index is a runtime value), as do a union's members (one slot). Two `ref`s may share; a `ref` scalar is exempt (passed by value), a `mut` scalar is not (`swap(n, n)`). This is about the slots arguments point into, not heap aliasing: two fields holding one reference-counted array still share its buffer, as two variables can. **A bare argument is a value, whatever its `mut` neighbour does**: in `f(ys, ys)` with `(xs: []T, m: mut []T)`, `m = [...]` leaves `xs` the array the call was given, and so does `put(ys[0], zs)` writing `zs[0]` after `var zs = ys` (11/11; until then the bare one read freed memory).

**Storage inside a box can't be lent by reference beside a `mut` that can hold that box** (`lyra-E097`): `via(ys[0], zs)` with `(s: ref string, zs: mut []string)` is refused, because after `var zs = ys` the two names are one array, and growing `zs` frees the buffer `ys[0]` points into. Places can't tell two names apart, so it is asked by type: whether the `mut` argument's type can hold the box the lent storage is in (`[]string` can hold a `[]string`; a `mut Fonts` beside `w.host`, with `w` a `shared Running`, can't). Copy the element into a local and pass that. A `mut` scalar beside it (`fine(ys[0], n)`), an element of a fixed-size array and a scalar `ref` (a value) stay legal.

**A by-reference argument's place is found after every argument has run**, its indexes having run in their turn, as an assignment's is: `add(ys[0], renew(ys))` lends the array `renew` left, and an index out of range traps after the other arguments, against that array. The same goes for a builtin's receiver: in `xs.push(f())`, `f` may reassign `xs` and the value goes into what `xs` then is.

**An array or `shared` value can't be lent to a function returning a sequence** (`lyra-E092`). `each(ys[0])` and `each(hs[0].p)` are refused, a local's included, because the body runs between the consumer's iterations and the consumer can reassign the array or grow it. Copy it into a local and pass that, or take it by value. What no box holds stays legal: the whole array (`walk(ys)`), a local (`each(p)`), an element of a fixed-size array, a temporary, a scalar. **A sequence held as a value can't take a by-reference parameter at all**, `ref` or `mut`, as its frame outlives the call: `var s = each(p)` is refused, where `for v in each(p)` isn't.

**A mutable global's array or `shared` value can't be lent out** (`lyra-E091`). `add(g[0])`, `read(b.xs[i])` and `hs[0].update()` are refused when `g`, `b` or `hs` is a module-level `var`, because any function can reassign the global or grow the array while the callee holds the borrow, which would free the storage under it. It is about what the call could do, not what this callee does. Copy it into a local, pass that, and assign it back. What no box holds stays legal: the whole global (`fill(g)`), a field of a stack struct (`add(b.n)`, `fill(b.xs)`), an element of a fixed-size array (`add(fixed[0])`), and a scalar through `ref`, which is a value. So does a builtin's receiver (`g[0].push(1)`) and a C function's argument.

**Nor can storage inside a box be lent to a call that can write a mutable global able to hold that box** (`lyra-E098`): `var zs = g; via(zs[0])` is refused when `via`, or anything it may run, grows, replaces or rewrites `g`, because the two names are one array and growing `g` frees the buffer `zs[0]` points into. A parameter's array is asked the same way, since a caller may have passed the global. What a call may run is its callee's every write, through the functions it names, the lambdas written in it, the methods its calls dispatch to, and the lambdas and functions named at the call itself — and a call through a function value (a field, a local, a global `var`, an element) may run any function that escapes as a value with as many parameters, since a function reaches a struct or a collection only by escaping. It is asked by type, as E097 is: a callee that writes only a `[]i64` global leaves a `[]string`'s element alone. Copy the element into a local and pass that.

### Shadowing a binding

A `let`/`var`, a `for` variable or a pattern binding may take a name already in scope — a parameter, an outer local, a pattern binding, or the same block's earlier `let` (`let x = x + 1`) — at any type. A destructuring and a `let … else` are `let`s here: each rebinds a name the block bound either way (`let Some(v) = m else { … }` twice, then `let v = v + 1`). **It is in effect from the end of its declaration to the end of its scope**, so its own initializer and every use before it read the previous binding: in `let c = c.side + 1; c * 2` the first `c` is the parameter, the second the `i64`. A `for` variable is in effect in the body only (`for c in c` iterates the outer `c`), and a pattern binding in its arm. Shadowing is how a borrowed parameter is "reassigned" (`lyra-E025`), and the shadow brings its own rules: a `var` over a borrowed parameter may be written, a `let` over a `mut` one may not. A `let`/`var` (a destructuring or `let … else` among them) or a `for` variable shadowing a name from an enclosing scope, parameters included, warns `lyra-W001`; a same-block rebinding, a pattern binding, `_` and a destructuring loop's hidden element do not. **A prelude receiver method is not shadowed**: a local `any`, `index` or `count` leaves `xs.any(p)` reaching the method, so it does not warn; only the free-call spelling `any(xs, p)` is hidden by it.

### Compound assignment

`+= -= *= /= %= &= |= ~= <<= >>=` target any place `=` accepts (`counts[i].n += 1`) under the same writability rules. **The right side binds every arithmetic and bitwise operator**: `r += x & 0x60` is `r += (x & 0x60)` (before 09/28 the bitwise ones closed the assignment first). **Not a desugaring**: the path's operands run once, so `xs[idx()] += 5` calls `idx` once. The place is read before the right side runs, and an index out of range traps there, and it is written after: where `f` reassigns `g`, `g[1] += f()` adds to the old element and stores into the new array. An overloaded operator is reached through it.

### Tuple assignment

`(a, b) = (b, a)`, `(q, r) = divmod(n, d)`.

- Targets are places (name, `p.x`, `xs[i]`, `p.0`, `p^`); anything else is refused by the collector, a constructor target by name. `a, b = b, a` is not a form.
- **RHS evaluated to a tuple first, then places written left to right**; each address computed once, after the RHS.
- Collector desugaring (not a statement kind): `{ let (t0, t1) = rhs; p0 = t0; p1 = t1 }` with position-stamped names in their own scope. Later passes never see it. The target parses as `tuple_literal` (a place-tuple rule would be a reduce-reduce conflict).
- Places are the RHS's context: `(a, b) = (4.0, 0.5)` on f32 narrows both. The desugared `let` records its assignments in `DestructuringDeclStmt.Assigns` for this. A mismatch is reported with the stand-alone assignment's message.
- Any tuple destructuring arity mismatch reports once; unpaired names are bound untyped (no cascading "undefined identifier").

### Loops

- **Three keywords, one per shape**: `loop { … }` runs until a `break` or `return`; `while cond { … }` runs while a `bool` holds; `for x in xs { … }` iterates. `for` always iterates — there is no bare `for`, no `for cond`, and **no C-style `for init; cond; post`** (removed 10/08: a counted loop is `for i in 0..<n`). Each takes a label (`outer: loop { … }`), and `break value` gives any of them a value.
- **`while let p = v { … }` runs while `v` matches `p`**, re-evaluating `v` before every pass, with `p`'s names bound in the body only. It is `loop { if let p = v { … } else { break } }` — the collector erases it to exactly that — so the pattern follows `if let`'s rules (any pattern, refutable or not; a `weak` value is upgraded) and `continue` returns to the match. It is a statement, like `if let`, and can finish.
- **`for x in ys` walks the array `ys` held when it started**, whatever the body does to the name: `ys = […]` in the body takes effect after the loop, and the walk and `x` keep reading the old array, which stays alive until the loop is left by any way. So does a string, a comprehension's source, and a `gen` taking the array by value. `ys.push(v)` doesn't add iterations, and **the walk ends where the array now does**: after `ys.clear()` (or `pop`, `truncate`) it reads nothing past the new length, whichever name or call cleared it. An element written (`ys[i] = v`) is seen by later iterations, and `x` keeps the value it was bound to — by any name the write comes through (`zs[i] = v` or `zs.clear()` after `var zs = ys`, a struct holding the array, a call handed it), and through a call that can write a global the loop walks (11/11). A stack fixed-size array is its own storage, so assigning to it is that same element write: the rest of the walk sees the new elements. A `shared` one is a box, and behaves as `[]T` does. A `gen` taking `ref []T` walks what its place holds at the `for`, and one that indexes (`xs[i]`) reads the place afresh each time.
- **`for x in [1.0, 2.0]` walks an `[]f64`**: an array of untyped literals settles to its defaults, as `let xs = [1.0, 2.0]` does, and `x` is an `f64` — so passing it to an `f32` parameter is refused, as `xs[0]` would be. Annotate the array (`let scales: []f32 = …`) or the variable (`for x: f32 in …`) for another width: **a written loop-variable type settles the literals** as an annotated array does (`for k: f32 in [-1.0, 1.0]` walks an `[]f32`; until 10/27 the array stayed `[]f64` and `k * step` was invalid IR). A range keeps its own rule. The settled type is pushed down to every element, so `for x in [w, 0.0]` with `w` an `f32` walks an `[]f32` and its `0.0` is an `f32` too. (Until 10/21 `x` stayed untyped there and such a call passed the `f64` unconverted.)
- **`loop { … }` with no `break` that leaves it is `never`**, so a function with a return type may end in one. `while` and `for` can finish, and a function with a return type that ends in one is refused.
- **A literal condition warns `lyra-W027`**: `if true`, `if false`, `while false` (the body never runs), and `while true`, whose message names `loop { … }` — it has a condition, so it can finish as far as types are concerned, and a function ending in it is refused where `loop { … }` is not.

### `return`

- **A `return` with no value is a void function's** (and a generator's, which it ends): in a
  function declared to return a value it is refused, at the body's top level and nested in an
  `if`, a loop or a `match` arm alike — `if done { return }` in a `-> (Studio, []Work)`
  function must say what it returns. Until 11/11 it was accepted, and the caller read whatever
  the return slot held.

### Patterns

- **One meaning in every position** — a `match` arm, `if let`, `while let`, `let`, `let … else` and a parameter. A literal, range or regex at any depth is checked against the type in its position by the rule a `match` on that type applies.
- **Tuple rest**: `(a, ...mid, z)` — positions after the rest count from the end, and `mid` binds a **tuple** of what it covers, whatever the count (one position is a one-element tuple, none is `()`). The same in a constructor payload: `Tri(i, ...more)`.
- **Array rest is the tail**: `[h, ...t]`. A rest before the end of an array pattern, or a second rest in any pattern, is `lyra-E076`.
- `Rect _` stands for `Rect(_, _)`, and `Rect pair` for `Rect(...pair)`: one name for a multi-field payload binds it as a tuple of the fields. With one field, `Some x` binds the field itself.
- **`if let p = v { A } else { B }` is a value where it ends a block whose value is used** — a function body not declared `void`, written or inferred (11/02), an `if` branch, a `match` arm, a `let` initializer — and means `match v { p => A, _ => B }` there, arms agreeing like any value's branches: `let f = (m: Maybe<i64>) => { if let Some(v) = m { v } else { 0 } }` returns `i64`, and `{ v } else { add(1) }` is refused unless the function is declared `void`, by its signature or by a callback's expected type. Elsewhere it is a statement, its branches checked for effect. Without an `else`, or over a `weak` value (which it upgrades), it is always a statement. **A `match` arm's body may be one unbraced** (`_ => if let Some(v) = m { v } else { 0 }`, since 10/27), meaning the braced `_ => { if let … }`. Any other statement ending such a block is no value: refused in a body with a return type unless it cannot fall through (a `return`, or branches that all leave), and `void` in a value block. Until 09/28 both type-checked and the backend refused them. **An `if let`'s `else` chains as an `if`'s does** — `else if c { … }`, `else if let q = w { … }` — and an `if`'s `else` may be an `if let`; each means the braced `else { if … }`, so a chain ending a value block is a value, and `p`'s names reach only `A`.
- A capitalized name in a pattern is a constructor. Comparing against a `const` is a guard: `v if v == LIMIT` (`lyra-E057`).
- **A range bound may be a `const`**: `LOW..<=HIGH`, `..<LIMIT`. It is the folded value, so exhaustiveness, overlap and `lyra-E048` read the number. The `const` must be in scope unqualified (import it by name) and fold to an integer, or a float for a float scrutinee; a float bound on an integer scrutinee is an error.
- An all-caps constructor takes its payload in parentheses in a pattern: `CD(x)`, not `CD x`.
- **`_` binds nothing, so it may repeat** — in a pattern and in a parameter list, a function's or a lambda's: `(_, _) => 0` takes two arguments and ignores both. Until 10/02 a second `_` parameter was "already declared".
- **A plain `let` and a parameter take only a pattern that cannot fail** (`lyra-E077`): `let Some(v) = m` needs `let … else`, and a parameter wants a plain name and a `match`. A literal, range, regex or array pattern can fail; a one-constructor `data` pattern cannot (`let W(x) = w`).
- **An arm an earlier unguarded arm already covers warns `lyra-W021`** — a bind-only or irrefutable pattern, an alternation's alternative, or the same literal repeated (`1 => …, 1 => …`). A range arm that overlaps an earlier one only in part warns `lyra-W028`: narrow it rather than delete it.
- **A `data` match covers a constructor only where it covers its payloads** (`lyra-E009`): `Some(0) => …, None => …` is not exhaustive. Coverage may be spread across arms at any depth, nested tuples and structs included.

### Operator overloading

Arithmetic/bitwise overload; comparisons do not.

```lyra
trait Add { (_+_): (Self, Self) -> Self }
impl Add for Vec2 { (_+_) = (self, o) => Vec2 { x: self.x + o.x, y: self.y + o.y } }
```

- `+ - * / % << >> & | ~`, prefix `-`/`~`, and compound assignments dispatch by **method name**; the trait name is the author's. Two traits providing one operator for one type is an ambiguity at the operator.
- `Eq`/`Ord` own the comparisons (`<` and `<=>` must agree); `(_==_)` as a method name is `lyra-E039`. The prelude marks them `@builtin(Eq)`/`@builtin(Ord)` — found by identity, so a user `trait Ord` is ordinary.
- **A function value has no equality**, and neither has a type holding one by value — a field, an element, a tuple position or a payload, `Maybe<() -> void>` included — unless an `Eq` impl for that type says what equality means. `==`/`!=` on one is refused where it is written, naming the path to the function (`run: () -> void`, `Some.0`); a nested type's own impl does not count, since the structural comparison never asks it.
- A primitive (unstripped) is never routed through an impl: `impl Add for i64` is inert; a nominal `type` over a scalar **is** routed.
- An operator is a call for `pure`/`det`/`noalloc`.
- Inert with a warning: `&&`/`||`, `!`, `**`, suffix `_++`/`_--`.
- A type-parameter operand resolves via a `where` bound: `let sum<t> where t: Add = (a: t, b: t) -> t => a + b`.
- Parses: `Cents(150) + Cents(275)`, `(a + b).x`. Each node has exactly one derivation path (grammar partition rule).

### `min` / `max` / `clamp`

Prelude, `where t: Ord`, `self` receiver (`a.min(b)` = `min(a, b)`). `min` keeps `self` on a tie, `max` takes `other`. `clamp` traps on `lo > hi`. Prelude implements `Ord` for integer widths and `rune` so the bound is satisfiable (`3 < 5` stays a machine compare).
- **Floats have no `Ord`** (NaN), so they cannot be sorted generically — but `min`/`max`/`clamp` have **concrete `f16`/`f32`/`f64` overloads** beside the generic ones (the generic is the set's fallback, below). Same tie rules (`0.0.min(-0.0)` is `0.0`). **A NaN operand traps** (`min: NaN has no order`), as `floor`/`round` do: IEEE `minNum` (C `fmin`) would answer the other operand and hide the bug, and propagating (JS, Go) would surface it downstream of its cause.

---

## 3. Collections and Strings

### Arrays

- **The spelling is the flavor**: `[1, 2, 3]` is a dynamic `[]T` (a heap box; allocates, so `noalloc` refuses it) and `#[1, 2, 3]` a fixed `[3]T` (inline storage; never allocates). No context changes it, anywhere — an annotation, argument, return, payload, receiver or branch.
- **Neither converts** (`lyra-E079`, naming the other spelling): `[1, 2]` where a `[2]i64` is wanted, `#[1, 2]` where a `[]i64` is. A fixed-array binding does not widen either (`let xs = #[1, 2]; xs.map(f)` is refused); `.slice(0, n)` is the explicit copy.
- **Element types still come from context**: `let xs: []u8 = [1, 2]`, `let m: [][]u8 = [[1], [2, 3]]`, `-> []u8 => if c { [1] } else { [2, 3] }`. An empty `[]` takes any element type; `#[]` is `[0]T`. A comprehension's result takes it the same way (`let xs: []u8 = [i in 0..<3 | 7]`, `[p in 0..<4 | None]` under `[]Maybe<i16>`), and so does each element of a tuple literal, a construction inside included (`(9, Some(-3))` under `(u8, Maybe<i16>)`).
- `#[` is one token: `# [1]` is not a fixed array. Array *patterns* (`[a, b, ...rest]`) match either flavor.
- **`==`/`!=` are structural**: a fixed array compares element-wise, a dynamic array by length and then elements in order, recursing into nested arrays, strings, structs and `data` payloads.
- Elements: any type but `void` (tuples, raw pointers, anonymous structs), optionally with one allocation or `weak` modifier (`[]shared Node`).
- Layout `{rc, weak, len, cap, T*}`: elements behind a pointer so growth cannot move the box (one extra load per access).
- `xs.push(v)`: amortized doubling, `mut` receiver (same diagnostic as `xs[i] = v`), `noalloc` refuses.
- `xs.push_from(p, n)`: `n` elements read through `p: ^T` appended in one copy — a C buffer into a `[]T` (§ Raw pointers). `unsafe`; `mut` receiver; `noalloc` refuses.
- `xs.pop()`: the last element moved out as `Some`, or `None` when empty; `xs.truncate(n)` keeps the first n, releasing the rest (n past the length keeps all; negative traps); `xs.clear()` is `truncate(0)`. All three keep the buffer, write through a `mut` receiver, and are `noalloc`-legal. `truncate` on an integer is still narrowing (§ Overflow): the receiver tells them apart.
- `xs.slice(start, end)`: half-open, **always `[]T`** even from `[N]T`, **copies** (`noalloc` refuses). `end == len` legal, `start == end` empty; negative, past-length or inverted bounds trap.

**Spread `[...xs, v]`**
- Operand is any postfix expression (`...f(x)`, `...h.xs`).
- Result is **always `[]T`**, even if all operands are fixed. `#[...xs]` is `lyra-E078`: a fixed array's length is part of its type.
- Allocates once, sized from operand lengths; each operand evaluated once in order.
- Only inside an array literal (`lyra-E068`); `f(...xs)` refused. Non-array operand refused by name (`[..."ab"]` names `to_runes()`).

**Repeat `[v; n]` / `#[v; n]`**
- Value evaluated **once**; each slot retains it.
- `[v; n]` is `[]T` for any integer count; `#[v; n]` is `[n]T` and its count must fold (const chains work; `lyra-E056` otherwise, naming `[v; n]`).
- **`lyra-W019`**: repeating a value with shared mutable structure aliases it — `[[' '; W]; H]` is one row H times. Fires for a `[]T`, a `shared` aggregate with a writable field, or a struct/tuple/`data`/`[N]T` containing one. Silent for strings and `shared` scalars. `readonly` does not prevent the sharing. See `examples/life.lyra`.

**Comprehensions `[x in xs | guard | result]`**
- **`x in xs` is a comprehension clause** and `xs` is its **source**. A `gen` function is a
  *generator function*; nothing here is called a generator, because the word used to name
  both. Always qualified, because bare "clause" is a multi-clause function's arm — the two
  never appear unqualified in the same prose. (The grammar node and the AST field keep the
  name `generator`: a contract older than the convention.)
- The guards are optional (`[x in xs | x * 2]`), comma-separated, and **all must hold**. A
  guard is a comparison, a call, a name, or a field, element or tuple position (`[p in pairs
  | p.0 | p.1]`, since 10/29) — anything else is parenthesized, since a top-level `|` there
  separates the sections rather than or-ing two values.
- **A clause may write its variable's type** (`[i: u8 in 0..<10 | i]`, since 10/29), with
  a loop variable's meaning: a range counts at it, literal elements settle at it, and an
  array's elements must already be it.
- **Several clauses nest left to right**: in `[y in ys, x in xs | …]` the `y` clause is the
  outer loop, so `ys = [10, 20]`, `xs = [1, 2, 3]` yields the pairs in the order `10:1
  10:2 10:3 20:1 …`.
- A source is an array, a range, a string (by rune), or a `Seq`, **written** as a name
  (a constant's too, `PAIRS`, since 10/19), a call, a field or an element (`g.sprites`,
  `grid[0]`, since 09/29), a tuple's element (`g.1`, since 10/27), or a literal; anything
  else is parenthesized.
- **A source may name an earlier clause** (`[row in grid, cell in row | cell]`, since 11/03),
  and then runs once per iteration of the clauses before it. A source naming none runs once,
  before any loop, even beside one that does. Mentioning the name is what counts, so a lambda
  in the source that merely reuses it makes the source run per iteration too.
- **A `Seq` beside other clauses runs once per iteration of the clauses before it**, naming
  one or not (since 12/04), as a `for` over it nested in theirs would: `[x in [1, 2], w in
  words(3) | …]` calls `words` twice. A sequence *value* is pulled where it was left, so one
  walked whole on the first iteration yields nothing on the next.
- The box is allocated once at the product of the sources' lengths, computed up front. With a
  source naming an earlier clause, or a `Seq`, there is no such product: the box starts empty
  and grows.
- The result is any expression, and the brackets make a `[]T` — there is no `collect`.

**Sorting** (all ordinary Lyra in `std/prelude/array.lyra`):

| Method | Bound | In place | Stable | Allocates |
|---|---|---|---|---|
| `sort()` | `t: Ord` | yes (`mut`) | no | no |
| `sort_by(cmp)` | none | yes | no | no |
| `sorted()` | `t: Ord` | no, `pure` | yes | twice |
| `sorted_by(cmp)` | none | no | yes | twice |

- `sort` is an introsort: median-of-three Hoare quicksort, insertion sort under 16, falls to `heap_sort` past depth 2·log2(n) (never quadratic). `sorted` is bottom-up merge sort over a scratch buffer.
- `cmp: (t, t) -> Ordering` — the way to sort floats, by one field, or reversed. The `Ord` forms delegate with `pure (a, b) => a.compare(b)`.

**Destructuring `let` names own their values** (`let (x, y) = (b, a)` retains each managed leaf); match arm and `if let` names borrow.

### Strings

UTF-8, immutable `{ptr, byte_len, rune_count}`. The language is **rune-indexed**.

- **Interpolation** is `"${expr}"`, and **`${` has no escape**: the two characters as text are a raw string, `` `${` ``. A `$` not followed by `{` is ordinary text anywhere in the string, including last and right before an interpolation: `"$${n}"` is `$5`. An interpolation that runs past the end of its line is **`lyra-E080`** — it swallows source to the next `}`, declarations included, and still parses, so the report would otherwise be an undefined name far below. No program writes a newline inside `${…}`.
- **Raw strings** — `` `…` ``, `` #`…`# ``, `` ##`…`## `` — take every byte between the delimiters as the value: newlines, `\`, `${`, no escapes, no interpolation, no indentation stripping. Add a `#` pair to hold a backtick. A `/* glsl */` comment right before one is an editor marker (both extensions highlight the content as GLSL); the compiler ignores it.
- A **NUL sits at `data[byte_len]`**, never read by the language (interior NULs are legal), so `s.cstring_ptr()` (`unsafe`, `^u8`, checks for interior NUL) hands C a pointer without copying. Literal bytes are read-only — C writing through it faults.
- `s[i]` is the i-th code point (O(i)); `s.len()` is the rune count, O(1). **Use `for i, c in s`**, not `for i in 0..<s.len() { s[i] }` (O(n²)).
- `s.slice(start, end)`: half-open rune range, **allocates** (so `noalloc` refuses `slice` and `trim`). Like `s[i]` it is **O(start)** — it walks to find the rune — so a scanner that slices at its cursor is quadratic; walk `to_runes()` and slice *that* instead (measured 09/17: 26 s against 0.53 s over 200 KB). `trim`/`trim_start`/`trim_end` strip the five ASCII whitespace chars only.
- **Negative index traps**; provable negative is `lyra-E022` (naming `from_end`; for `slice` naming `slice(0, len() - 1)`). `from_end(k)` is 1-based end-relative for strings and arrays. `s[n]` is not an index; `slice(n, n)` is `""`.
- `starts_with`/`ends_with`: byte-level over `byte_len()` + `compare_bytes_at(offset, other)` (memcmp; `== 0` is a prefix test); exact because UTF-8 is prefix-free. `pure noalloc`.
- `index(needle, offset = 0) -> Maybe<i64>`: naive scan, offset and result in **rune** indices.
- `index`/`contains`/`split` are generic over `pub trait Needle`, implemented for `rune` and `string`. Two methods: `found_at(haystack, offset)` returns an `(Index, Length)` span and **walks from rune 0** (a rune offset is only reachable by counting), and `matches_at(haystack, rune_at, byte_at, here)` tests one position, which is what lets a stepping caller stay linear. `matches_at` is defaulted in terms of `found_at`, so an existing needle keeps working and only pays the old cost. `split` walks once and cuts parts out of the bytes, so it is **linear** (it was quadratic in both respects until 09/17: 600 K runes took 4.7 s, now ~10 ms). `split` on an empty separator traps, naming `to_runes() -> []rune`.
- `split` keeps empty parts (`"a,,b"` → 3); `split_when(pred)` **collapses** runs of boundaries and drops leading/trailing empties.
- `replace(from, to)` is `split(from).join(to)`: left to right, non-overlapping (`"aaa".replace("aa", "b")` is `"ba"`), and it traps on an empty `from` with its own message. `from` is a `string`, not any `Needle`, so that check can be made — write `"${r}"` for a rune.
- `lines()` splits on terminators, not on `\n`: `\r\n` is one, a trailing newline does not make a last empty line (`"a\nb\n"` → 2), and an interior blank line is a line. An empty string has none.
- `pad_start(width, fill = " ")` / `pad_end(width, fill = " ")` pad to `width` runes; a longer fill repeats and is cut to fit (JavaScript's `padStart`), and a string already at least `width` long is returned whole, never truncated.
- `strip_prefix`/`strip_suffix` answer `Maybe<string>` — the affix removed, or `None` when it was not there, so the affix's length is never written twice.
- `s.byte_offset(i) -> Maybe<i64>`: rune position → byte offset; end position answers `Some(byte_len)`; negative is `None`.
- ASCII classifiers (name is the boundary): `is_ascii_upper`, `_lower`, `_alpha`, `_digit`, `_punctuation`, `_printable` (space..`~`, not "not a control code"), `_control_code`, `is_ascii_space`. `is_ascii_alpha` splits `héllo`; use `is_ascii_space` for non-ASCII text.
- `to_ascii_lower`/`to_ascii_upper`: total (identity on non-letters), on both `rune` and `string`. ASCII only.
- **Bytes ↔ text** (builtins; both copy):
  - `bytes.decode_utf8() -> string` — **does not validate** (rune count = non-continuation bytes, like `read_line`).
  - `s.encode_utf8() -> []u8` — the only way to read a string's bytes.
  - `p.decode_utf8(byte_len)` on a `^u8` — `unsafe`; negative length traps, too-large cannot be caught. `std.ffi`'s `CBuffer.decode_utf8` is the checked form.
- A literal or constructor call is a postfix head: `"abc".len()`, `["x"; 3].join("-")`, `1.wrapping_add(2)`, `Some(1).unwrap_or(0)`.

### HashMap (`std.collections`)

`HashMap<k, v>` in `lyra/std/collections/hashmap.lyra`: one `[]Maybe<Entry<k, v>>`, open addressing, linear probing, power-of-two capacity, load ≤ 3/4, backward-shift deletion. Iteration order changes on growth — sort `keys()` if order matters.

- Key implements `Hash` (`hash: (Self) -> u64`; provided for ints, `rune`, `bool`, `string`). Invariant: `==`-equal values hash alike. Combine fields with `hash_combine`; the map finalizes every hash. No `Eq` bound (structural `==` works on type variables).
- `insert` returns nothing; `replace` returns the displaced value; `remove` returns the value (`let _ = m.remove(k)`) — avoids `lyra-W006` on discarded `Maybe`.
- Constructors `HashMap.new`, `HashMap.with_capacity` take type arguments from annotation or turbofish.

### Entities and components (`std.ecs`)

`Entities` hands out `Entity { index, generation }`; a despawned slot comes back with the next generation, so a kept entity goes stale (`is_alive` false, no store finds it). `Store<c>` is a sparse set: `values`/`owners` packed, `places` by slot; `remove` moves the last value into the hole and releases the one taken, so order is not insertion's. `store.each()`, `a.join(b)` and `a.join3(b, c)` are `gen` sequences of places (walking the smallest store), so a `for` over one allocates nothing and may write the stores' `values`. **A join traps when a store it walks is removed from** (which would skip the moved value): each store counts its removals in a `shared` box, since the join walks a copy of the store whose arrays are the store's own but whose numbers are those it began with. Mark with `entities.despawn_later(e)` inside the walk, and after it `despawn_marked()` answers the entities despawned (each once) to remove. **A value a despawned entity left behind** stays, still found by that stale entity, until `insert` gives the slot's next entity a value there (removing it first; a stale entity inserted over a newer one's value traps) or `store.prune(entities)` drops every value whose entity is out of play. **`place_of(e, guess)` looks at `guess` first** (an owner compared with its generation, so a wrong or stale guess is never believed): stores filled in the same order hold an entity's values at one place, and every join guesses the place it walks, so lined-up stores are joined without a lookup into `places`. The world struct and removing a despawned entity from each store are the game's.

### JSON (`std.json`)

`parse_json(text) -> Result<JsonValue, JsonError>` in `lyra/std/json.lyra`. `JsonValue` = `JsonNull | JsonBool | JsonNumber(f64) | JsonString | JsonArray([]JsonValue) | JsonObject([]JsonMember)`; `JsonError` has a message and **byte** offset.

- Accessors never trap: `field`/`element`/`as_number`/`as_int`/`as_text`/`as_bool` → `Maybe`; `elements`/`members` → empty for the wrong shape. `doc.field("nodes").unwrap_or(JsonNull).elements()`.
- Objects keep members in order with duplicates; `field` answers the last.
- Numbers are `f64`: exact up to 18 significant digits with exponent within 22; longer may be an ulp or two off.
- Parser is `pure` (threads a byte offset).

### Compression (`std.compress`), zip (`std.zip`), 7z (`std.sevenzip`) and RAR (`std.rar`)

`inflate(data) -> Result<[]u8, string>` undoes a **raw** DEFLATE stream (RFC 1951) — no zlib or gzip framing, which is the container's to read — and `crc32(data) -> u32` is the IEEE CRC those formats check with. `lzma_decode(data, properties, size)` undoes an LZMA stream as 7z stores one (properties and size beside it; an end marker is accepted), and `lzma2_decode(data)` an LZMA2 stream. `std.zip`: `zip_entries(archive) -> Result<[]ZipEntry, string>` from the central directory, `unzip(archive, entry) -> Result<[]u8, string>`, `is_zip(data)`, `entry.is_directory()`. `std.sevenzip`: `open_7z(archive) -> Result<SevenZip, string>` (its `entries`, each with `name`, `size`, `directory`), `extract_7z(archive, entry)`, `is_7z(data)`.

- `inflate`, `crc32`, `std.zip`, LZMA, `std.sevenzip` and `std.rar` are `pure`. `inflate` keeps its bit position and output as locals and its helpers answer by value (what they read, and how many bits it took); LZMA's and RAR's helpers advance a decoder through `mut` parameters instead, which costs nothing because the decoder is the entry point's own local (§ 5).
- `std.rar`: `open_rar(archive) -> Result<Rar, string>` (its `entries`, each with `name`, `size`, `directory`, `link`), `extract_rar(archive, entry)`, `is_rar(data)` (either format). **RAR 5 only**: every compression level, solid or not, and the x86, ARM and delta filters; the older format (RAR 1.5–4.x), encryption, multi-volume archives, RAR 7's algorithm and links' targets are refused by name. A file with only a BLAKE2 hash is extracted unverified. Written from RARLAB's format technote with libarchive's reader as the behavioural reference — never from unRAR, whose licence forbids use toward a RAR-compatible archiver. Not `pure`, as LZMA is not.
- `std.sevenzip` reads blocks of one coder — Copy, LZMA, LZMA2, DEFLATE — behind a plain or compressed header; a solid block is decompressed again for each entry extracted from it. Refused by name: other methods (PPMd, BZip2, …), coder chains (BCJ and other filters), encryption ("it needs a password"), and additional streams.
- `unzip` reads methods 0 (stored) and 8 (DEFLATE) and checks the size and CRC-32 the archive records. Refused, each with its own message: other methods, encryption, multi-disk and Zip64 archives.
- Names decode as UTF-8. The sizes come from the central directory, so entries written with data descriptors (streaming writers) read.

### PNG images (`std.png`)

`read_png(bytes) -> Result<Png, string>`, `pure`: a `Png` is its `width`, `height` and `rgba` (four bytes a pixel, rows top to bottom), and for an indexed image its `palette` (RGBA, four bytes an entry) and each pixel's `indices` — kept, since a pixel-art tool wants the artist's numbering, not only the colours. Every colour type at every depth PNG allows, all five row filters, and `tRNS` for the types without alpha; a 16-bit sample keeps its high byte and one under 8 bits is scaled to 0–255. Each chunk's CRC and the zlib header are checked. Refused by name: an interlaced image, an unknown critical chunk, and anything malformed. No writer yet.

### XML (`std.xml`)

`parse_xml(text) -> Result<Element, string>`, `pure`: an `Element` is its `name`, `attributes` (each a `name` and `value`, in the order written), `children`, and `text` — every piece of character data directly inside it, CDATA included, joined in order **with its whitespace**, since whether indentation means anything is the format's to say. Accessors: `attribute(name) -> Maybe<string>`, `child(name) -> Maybe<Element>` (the first), `children_named(name) -> []Element`. Read: both quotes, the five named entities, decimal and hex character references (`&#x41;`, lower-case `x` as XML has it), comments, CDATA, processing instructions and a DOCTYPE (skipped, internal subset and all). **Not read**: namespaces (a prefix stays part of the name, `svg:rect`), a DTD's declarations and its entities, line-end normalisation, and any check past tags closing in order. An error names its line. Tested against Go's `encoding/xml` (`cmd/lyrac/xml_test.go`). Written for Vega's Tiled import.

### TinyVG images (`std.tinyvg`)

`parse_tinyvg(bytes) -> Result<TinyVg, string>`, `pure`: a `TinyVg` is its `header` (`scale`, `encoding`, `unit_bits`, `width`, `height`), its `colors` (four `f32` channels each, as written — sRGB, or linear scRGB for `RgbaF32`) and its `commands`, a `data Command` with a variant for each of the format's ten, holding `Style`s (`Flat(index)`, `Linear`/`Radial { from, to, from_color, to_color }`), widths, points, rectangles and paths (`[]Segment`, each a `start` and `Instruction`s: an optional new line width and a `Step`). Units are `f32`, divided by their scale. Refused by name, with the byte: a custom colour encoding, a file ending before its end-of-document command, an undefined command, style or coordinate range, a colour index past the table, a polygon under three points, non-zero padding bits, a `VarUInt` past 32 bits. `tvg.render()` and `tvg.render_at(width, height)`, `pure`, draw it into a `Picture` (`width`, `height`, `rgba` as `std.png.write_png` takes it), as the format's Rendering chapter says: blending and gradients in linear light (a 2.2 power), lines with round ends and at least a pixel wide, fills by the even-odd rule. `parse_tinyvg_text(text)`, `pure`, reads the text form, `.tvgt`, into the same value, each number rounded as the binary stores it (a coordinate to the scale, a channel to its encoding), so a `.tvgt` and the `.tvg` made from it read equal; an error names its line. Tested in `cmd/lyrac/tinyvg_test.go`; `examples/ui/tinyvg.lyra` is a viewer for both.

### 3D models (`std.gltf`, `std.obj`)

`read_gltf(path) -> Result<Model, string>` reads a `.gltf` (its buffers and images beside it
or in data URIs) or a `.glb`; `parse_gltf(bytes, fetch)`, `pure`, is the same over bytes, with
`fetch` answering a relative URI. A `Model` is glTF's arrays as Lyra values — `meshes` (each
`Primitive` with its attributes as flat `[]f32`, `joints` and `indices` as `[]u32`, whatever
component type, normalization, stride or sparse accessor the file used), `materials`
(metallic-roughness, with `KHR_texture_transform`, `KHR_materials_emissive_strength`, `_unlit`,
`_transmission`, `_ior`, `_volume`, `_clearcoat`, `_sheen`, `_specular`, `_anisotropy`,
`_iridescence` and `_diffuse_transmission` read, textures and all; the draft
`_volume_scatter`'s multi-scatter colour, without its texture or anisotropy; the archived
`_pbrSpecularGlossiness` in place of metallic-roughness, `specular_glossiness` set: its diffuse
the base colour, its specular `specular_color`, `glossiness`, and its texture the
metallic-roughness one), `textures`, `images` (their bytes, undecoded), `samplers`,
`nodes`, `scenes`, `skins` and `animations` (each `Channel`'s keys and values as written).
Posing is the model's methods, all `pure`: `rest_pose()`, `posed(clip, time)` (Linear with
rotations slerped, Step, CubicSpline; held at a clip's ends), `world_matrices(pose)`,
`joint_matrices(skin, worlds)`, and `bounds(worlds)`, skinning on the CPU where a mesh has a
skin. A `Pose` holds the materials too (`pose.material_at(i)`): **`KHR_animation_pointer`**
channels move a material's texture transforms (the `TEXTURE_SLOTS` slots a `Material` has,
the core five numbered by `BASE_COLOR_SLOT` and the rest, then the extensions' from
`TRANSMISSION_SLOT` to `DIFFUSE_TRANSMISSION_COLOR_SLOT`) and its base colour, emissive, metallic, roughness and emissive
strength factors, and a node's properties; a pointer to anything else is a channel of target
`Unread`, kept and applied to nothing. A required extension not read here (meshopt) is
refused by name. **Draco** (`KHR_draco_mesh_compression`) is read given a decoder:
`read_gltf_with(path, draco)` and `parse_gltf_with(bytes, fetch, draco)`, `draco` answering a
primitive's compressed bytes, the Draco ids wanted and whether each is normalized with a
`DracoMesh` (`indices`, and `attributes` in the order asked) or `None` — `bindings.draco`'s
`decode_draco`, which std cannot import; `read_gltf` refuses a Draco model by name. **`KHR_lights_punctual`'s lights are read** into `model.lights` (each `Light`
a `Directional`, `Point` or `Spot` kind, its colour, intensity, range and cone, the
extension's defaults filled in) and carried by nodes (`node.light`); `placed_lights(pose, worlds)`
gives each drawn one (a node `KHR_node_visibility` hides carries none) where its node puts it, shining down the node's −Z.
**`EXT_mesh_gpu_instancing`'s instances are read** into `node.instances` (a matrix each, from
its translation, rotation and scale accessors); `node.placed(world)` is every place the node's
mesh is drawn — `world` alone, or `world` times each instance — which `bounds` frames.
`model.light_scale()` is what a renderer multiplies the lights and emission by: 1, or, where the
brightest light intensity or emission (times its strength) is past `PHOTOMETRIC` (256) — real-world
units, PlaysetLightTest's candela and lux — one over it, an exposure bringing that brightest to 1. **A primitive keeps its file's `mode`** (`POINTS`
through `TRIANGLE_FAN`); `primitive.listed()` spells a strip, loop or fan out as the list it
draws — `LINES` or `TRIANGLES`, each triangle wound as OpenGL winds it. **Morph targets are
read** as a primitive's `targets` (position and normal offsets) with a mesh's or node's default
`weights`; a `Pose` holds each node's weights (`pose.weights`, a clip's weights channels moving
them), and `morphed(primitive, weights)` gives the primitive with its targets blended in.
**Material variants are read** (`KHR_materials_variants`): their names into `model.variants`,
and each primitive's mappings as `variant_materials`; `primitive.material_in(variant)` is its
material in one, its own for -1 or a variant it maps nothing for, and `pose.variant` (-1 by
default) is the one a renderer shows.
Cameras and a target's tangent offsets are not read.

`std.obj`'s `read_obj(path)` reads a Wavefront OBJ and its MTL files into the same `Model`: one
mesh on one node, a primitive a material, each polygon a fan, texture coordinates flipped
upright, and MTL's colours, `d`/`Tr`, `Ke`, `Ns`, `Pr`/`Pm` and maps as metallic-roughness.

### Vectors and matrices (`std.math`)

`Vec3`, `Quat` and `Mat4` (`m: [16]f32`, **column-major**, so `a * b` applies `b` first), in
`f32`, right-handed and y up: `Vec3`'s `+`, `-`, `dot`, `cross`, `normalized`, `lerp`;
`Quat.about(axis, angle)`, `slerp`, `rotate`, `matrix`; `Mat4`'s `*`, `point`, `direction`,
`inverse`, `normal_matrix`, `decomposed`; and `translation`, `scaling`, `from_trs`,
`look_at(eye, target, up)` and `perspective(fovy, aspect, near, far)`, whose depth runs 0 to 1
as Metal's and Vulkan's do.

### Dates (`std.temporal`)

After the web's **Temporal** API: a wall-clock value and an exact instant are different
types, and arithmetic on a date is calendar arithmetic. ISO 8601 calendar only. Built slice
by slice against `examples/calendar`; what exists is what that program has needed.

- **`PlainDate`** — `type PlainDate = i64`, days since 1970-01-01, range `-271821-04-19`
  to `+275760-09-13` (Temporal's; ±10⁸ days, one extra at the start). **A day count because
  Lyra has no field privacy**: a three-field struct could be forged as 30 February by any
  module, and a day count has no invalid values. `year()`/`month()`/`day()` are O(1)
  computed methods (Howard Hinnant's civil algorithms).
- **Constructors are associated functions** (see "Calling on a type name"):
  `PlainDate.new(y, m, d) -> Maybe<PlainDate>` **rejects** a date that does not exist, like
  Temporal's constructor; `PlainDate.parse(s)` reads `YYYY-MM-DD` and `±YYYYYY-MM-DD`
  exactly (not `2026-9-18`, not `-000000`), and `show` writes the same forms.
- Properties: `day_of_week()` (**1 = Monday**, ISO), `day_of_year()`, `week_of_year()` (ISO:
  a week belongs to the year of its Thursday), `days_in_month()`, `days_in_year()`,
  `in_leap_year()`.
- `add(d)`/`subtract(d)` take a `Duration` with Temporal's default **constrain** overflow:
  years and months first, the day clamped to the new month (31 Jan + 1 month = 28/29 Feb),
  then weeks and days; clock fields count in whole days. `with_day(n)` clamps.
  `until(other)`/`since(other)` answer days. `Ord`, so `<` and `sorted()` work.
- **`Duration`** — Temporal's ten fields, not a count of nanoseconds, since a month has no
  fixed length. Builders `Duration.years`/`months`/`weeks`/`days(n)`, `Duration.zero()` for the
  zero, `negated()`. No field privacy, so a mixed-sign duration can be written; `add` applies it
  in Temporal's field order.
- **`PlainDate.today()`** — `Now.plainDateISO()`: the system clock plus the local zone's current
  UTC offset, read from `localtime_r`'s `tm_gmtoff`. An `extern` rather than a builtin, because
  `struct tm` has **one layout on both platforms** (56 bytes, `tm_gmtoff` at 40 — measured),
  unlike `struct dirent`. It reads the clock, so it is neither `pure` nor `det`; take a
  `PlainDate` parameter and call it once at the edge.
- **`PlainTime`** — `type PlainTime = i64`, nanoseconds since midnight, for `PlainDate`'s
  reason. `PlainTime.new(h, m = 0, s = 0) -> Maybe` rejects `24:00` and `:60`;
  `PlainTime.parse` reads `HH:MM`, `HH:MM:SS` and a one-to-nine-digit fraction; `show`
  writes seconds always and a fraction only when there is one. `hour()`/`minute()`/
  `second()`, `Ord`. A day is exactly 24 hours: a wall-clock time has no zone.
- **`PlainDateTime`** — a **struct** `{ date, time }`, safely: any existing date with any
  existing time exists, so the invariant lives in the fields' types. `d.to_plain_date_time(t)`,
  `PlainDateTime.parse("…T…")` (a `T`, not a space), `add`/`subtract` (calendar units
  first, then clock units **carrying whole days**: 23:30 + 1h is the next day),
  `until`/`since` balanced **days down to nanoseconds**, every field sharing the whole's sign.
- `Duration` clock builders `Duration.hours`/`minutes`/`seconds(n)`, and **`Duration.parse`** for ISO
  8601 (`PT30M`, `-P1DT2H3.5S`) — fields **as written, not balanced** (`PT90M` stays ninety
  minutes); refuses units out of order or repeated, an empty `P` or `T`, and a fraction on
  anything but seconds.
- **`PlainDateTime.now()`** — `Now.plainDateTimeISO()`, the clock plus the local offset;
  `PlainDate.today()` is its date. A wall-clock reading, so it can go backwards across a DST change.
- **`PlainTime` arithmetic**: `add`/`subtract` **wrap at midnight** and ignore the calendar
  units, days included (a time has no date to carry into); `until`/`since` never wrap and
  balance **hours down to nanoseconds** (23:00 until 01:00 is `-22h`).
- **`Duration` arithmetic** — `add`/`subtract -> Maybe<Duration>`, `None` when either side
  has years, months or weeks (their length needs a date); a day is 24 hours. The sum is
  balanced up to the **larger of the two largest units written**, Temporal's rule:
  `PT90M + PT30M` is `PT120M`, `PT1H + PT90M` is `PT2H30M`.
  `compare_durations(a, b) -> Maybe<Ordering>` — a function, not `Ord`, since the order is
  partial; field-identical durations are `Equal` even with calendar units.
  `total(unit: TimeUnit) -> Maybe<f64>`, `TimeUnit` being `Days` down to `Nanoseconds`.
- **`TimeZone`** — a zone's rules, read from the system's IANA database (`/usr/share/zoneinfo`, RFC 8536), not from libc: `TimeZone.load(name)`, `offset_at`, `abbreviation_at`, `is_dst_at`, `next_transition`, all in epoch seconds. The database is `TZDIR` when set and non-empty, else `/usr/share/zoneinfo` — which is how a test pins the data it reads, since a country changing its rules moves the system copy under every test that reads it. The **64-bit block** is the one read, so a transition past 2038 survives, and **the POSIX footer** (`EST5EDT,M3.2.0,M11.1.0`) governs every instant from the last transition on — a table stops around 2037 and the rule after it does not, so a schedule projecting a decade ahead needs it. POSIX writes its offsets **west**-positive (`EST5` is −5·3600 east), `Mm.w.d` means the `w`th `d`-day of month `m` with 5 meaning the last, and `Jn`/`n` are the two day-count forms. `next_transition` projects from the rule once past the table. POSIX only, as `std.path` is. A name reaching the filesystem is checked: `..` and a leading `/` are refused.
- **`Instant`** — `type Instant = i128`, nanoseconds since the epoch (an `i64` of them runs out in 2262), range ±10⁸ days as Temporal's is. `Instant.new(sec, nsec)`, `Instant.now()`, `epoch_second`/`epoch_nanosecond`/`nanosecond_of_second`, `add`/`subtract` (**calendar units refused** — a day is not a fixed length of time where a zone changes offset), `until`/`since` balanced hours-down, `Ord`, and `Show` as `…Z`.
- **`ZonedDateTime`** — a struct `{ instant, zone }`, and the local fields are computed, never stored: the clock reading `01:30` on a fall-back morning names two instants, so a struct holding `01:30` could not say which. `to_zoned_date_time(zone)`, `ZonedDateTime.now`, `to_instant`, `offset_seconds`, `abbreviation`, `is_dst`, `to_plain_date_time`/`to_plain_date`/`to_plain_time`. `Show` is RFC 9557's `2026-09-22T14:30:00-04:00[America/New_York]` — all three parts, since any two are ambiguous — and **`ZonedDateTime.parse` reads it back**: the bracketed zone is required, the offset optional, and where it is written *it decides*, which is how `01:30-04:00` and `01:30-05:00` name two different instants on a fall-back morning. An offset the zone was not using is refused (Temporal's `offset: 'reject'`). Not `pure`: it reads the zone database. `Instant.parse` is the same for `…Z` or any offset, and is `pure` — an offset names an instant without a zone. **`<=>` compares instants and `==` is structural** (instant *and* zone), which is Temporal's `compare`/`equals` split.
- **Disambiguation** — `PlainDateTime.to_zoned_date_time(zone, how)` going the other way, where a wall clock is not a moment: `02:30` never happens on a spring-forward morning and `01:30` happens twice on a fall-back one. `possible_instants` answers 0, 1 or 2 candidates; `Disambiguation` is `Compatible` (the default: forward across a gap, the first of a repeat), `Earlier`, `Later`, `Reject` (`None`). Temporal's option, and its defaults.
- **`ZonedDateTime.add`/`subtract`** — **calendar units move the wall clock and clock units move the timeline**: a week after 09:00 is 09:00, while 168 hours after it is 08:00 or 10:00 when the clocks changed. This is what a `Duration`'s split between calendar and clock fields is *for*; the calendar part is resolved by `how`, since a monthly 02:30 meets the March morning that has no 02:30.
- Not built: a `reject` overflow on arithmetic,
  rounding, sub-second accessors, and month and weekday **names** (Temporal leaves those to
  `Intl`; the calendar holds its own).

### Lazy sequences

A `gen` function yields into a `Seq<t>`; combinators are Lyra in `std/prelude/seq.lyra` (`seq`, `map`, `filter`, `take`, `take_while`, `zip`, `to_array`, `sum`, `count`, `first`).

- **Consumed where written** (`for x in xs.seq().filter(p).map(f)`, or a terminal like `sum`): one fused loop, no allocation.
- **Held as a value** (binding, argument, field): a cursor over an LLVM coroutine; `s.next()` steps it (`mut` receiver); copies share the cursor; the last reference destroys the coroutine. **One walked to its end stays there**: a second `for` over it runs no iterations and `next()` answers `None`.
- `Seq<t>` is compiler-known by name, declared nowhere; a program's own `Seq` wins.
- A `gen` function (a **generator function** — never just "generator", which used to name a comprehension clause too) must declare `-> Seq<t>`; body is void; `yield e` checks `e: t`; `yield from s` lowers only for sequences (write the loop for arrays/ranges).
- Consumers: `for-in` and comprehensions. Brackets make an array; there is no `collect`. Eager `map`/`filter` on `[]t` coexist via receiver-keyed overloading.
- **Sequence values need clang ≥ 15** (coroutine splitting). `lyrac` probes once and refuses by name, keeping the `.ll`; backend tests skip.
- Still refused by name: a plain function returning a sequence from a block body, a lambda literal inside a `gen` used as a value, a `mut` parameter on one, `yield from` over a non-sequence.
- `examples/primes.lyra` is the target program.

---

## 4. Traits, Generics and Dispatch

In a trait method's signature `Self` is the implementing type at any depth: `(Self) -> []Self`, `Maybe<Self>`, `(Self, Self)` and a callback's `(Self) -> Self` all mean it, in the impl and at the call.

An impl method the trait does not declare warns `lyra-W029` — usually a misspelt method name, or a method the trait has since dropped.

### Supertraits

`trait B: A`: every implementer of `B` must implement `A` (`lyra-E040`, at each `impl`), and a `where t: B` bound reaches `A`'s methods and satisfies `where u: A`. Cycles are legal (always implemented together). Bodies are optional:

```lyra
trait Arithmetic: Add + Sub + Mul + Div
impl Arithmetic for Vec2      // still required; missing Mul is refused here
```

### Default methods

```lyra
trait Named {
  pure name: (Self) -> string
  pure shout: (Self) -> string = (self) => self.name() ++ "!"
}
```

- A default is generic code: `Self` is a type variable bounded by the trait; checked once, compiled per implementer. It may call only methods of the trait or its supertraits.
- An impl's own clause wins; a default calling another default reaches that method's override.
- The trait's declared bound (e.g. `pure`) is enforced and reported **at the default**, not at inheriting impls.
- A bound the default needs goes on the trait as a supertrait (`trait Doubled: Show`).

### Calling on a receiver

Opt in by naming the first parameter `self`.

- **UFCS:** `m.unwrap_or(0)` → `unwrap_or(m, 0)`, rewritten before anything downstream. `own` receivers refused. A type-parameter receiver resolves against functions generic in their receiver (`a.max(b)` under `where t: Ord`).
- **A more specific impl wins** (09/23). Where several impls of *one* trait match a
  receiver, the one whose target the others subsume is taken: `impl Show for Box<i64>`
  beside `impl Show<t> for Box<t>` dispatches to the concrete one for a `Box<i64>` and to
  the generic one for everything else. Specificity is subsumption — `Box<t>` matches
  `Box<i64>` and `Box<i64>` matches `Box<t>` not at all. **Incomparable targets stay
  ambiguous** (`Pair<i64, b>` beside `Pair<a, i64>`: each covers values the other does not),
  and ranking never reaches **across traits** — two traits providing one method name is a
  choice for the caller to state (`Pilot::fly(b)`), not a question about which target is
  narrower. Identical targets are still refused at the impls (`lyra-E037`).
- **Receiver-keyed overloading:** one module may declare a name several times if each takes `self` with a different receiver type head (`Maybe<t>` vs `Result<t,e>`); a second `Maybe<…>` is refused. **The head is the type's, not its spelling**: an `alias` is the type it names, so `self: A` beside `self: []i64` (with `alias A = []i64`) is one head twice and refused, and `self: A` takes a method call on any `[]i64`. A name still may not be exported by two modules.
  - **One generic fallback per set:** a member whose receiver is a bare type variable (`self: t`) is admitted and **ranked below every concrete member** — it answers only when none accepts the receiver (the prelude's `min<t> where t: Ord` beside `min(self: f64, …)`). A second one is refused. "This type beats any type" is the only ranking; there is none between concrete types. It applies to method calls across modules too, so `x.f()` and `f(x)` agree.
  - An untyped literal receiver is read at its default for this choice (`min(1.5, 2.0)` reaches `self: f64`).
  - **Through a namespace too**: `collision.mirrored(s, 8)` picks its member by `s`, as `s.mirrored(8)` and an imported `mirrored(s, 8)` do — the set is one member of the module, chosen at the call (10/02; before, the namespace lookup reported no such member).
- Method calls resolve against the receiver's type and need no import of the underlying free function — but the function must be one this file could have named: `pub`, in a module this file imports (in any form), in this file's own module, or in the prelude. A module's **private** function is not a method anywhere else, which is what privacy has to mean: before 09/22 it was still a *candidate*, so importing one name from a module made an unrelated call ambiguous with a function the caller could not name, let alone call.
- **The import list breaks a tie between methods; it does not gate the call.** Two reachable candidates accepting one receiver is ambiguous (`lyra-E001`), and naming one of them in an import settles it — as does declaring your own, which wins first. Leaving a method out of the list is **not** an error: `import std.collections.{ parse_args }` still admits `args.value(…)`. Requiring the name was measured and rejected (todo.md, 09/22): accessors on types that cannot have public fields are ordinary methods here, so the rule would tax exactly the code the lack of field privacy forces, and would put names like `day` and `value` in the file's bare scope, where they shadow the locals those calls are assigned to. It is also **not** Rust's rule, which imports a *trait* and never binds the method name.
  - So a listed name that this file only ever calls method-style is doing no work, and is `lyra-W004` ("only ever called method-style"): `import lib` alone compiles. It is silent when a module **this file can reach** (its own, the prelude, or one it imports) also exports the name, since there the list is breaking a tie. The warning depends on the file and its imports alone: a module elsewhere in the program is never a candidate here, so it can't make the list load-bearing. Until 10/02 any module the entry loaded silenced it.
  - **A listed type whose methods this file calls is used**, though the file never writes it: `import path.{ Reach }` beside nothing but `r.reaches(m, h)` (`r` from another module) is what brings `path` into reach, and without it the call is refused (12/09). Only that name is spared: an unused name beside it still warns. Where the list is the module's only reach and no name in it is used, as with a method on a generic receiver, the warning says to write `import path` rather than delete the line.
- A type named inside a declaration — a constructor's payload, a field — means what it means in the **declaring** module. `Cons(n) =>` in an importer binds `n` at the library's `Node`, even when `Node` is private there or the importer declares its own; naming the private type explicitly is still refused.

### Methods grouped in an `impl` block

```lyra
impl Person {
  pub let say_hi = (self) => println("Hello, ${self.name}")
  let birthday = (self: mut, age: u8) => { self.age = age }
}
```

**Sugar for top-level functions, erased by the collector** (10/07): each member is exactly
`let say_hi = (self: Person) => …` written at the top level, so everything in "Calling on a
receiver" above applies unchanged — both spellings, receiver-keyed overloading (the same
name in `impl Person` and `impl Robot`), `pub`, privacy, `///` docs on each member. Any type
may head a block — a builtin, or a bare variable: `impl t where t: Ord { … }` is the
generic fallback (`self: t`) the prelude's `min`/`max` are. The free form stays, and nothing
has to move into a block.

- **A member is a `let` binding a function**, written with every form a top-level `let` takes
  (modifiers, attributes, `<…>`/`where`, the `let f(self) => …` sugar). `self` takes the block's
  type: write `self`, or `self: mut` / `self: ref` for the mode — the mode binds to the type, as
  everywhere, so it stays after the colon. **A member with no `self` first is an associated
  function**, called through the type's name (see "Calling on a type name").
- **`Self` is the block's type** (11/13), throughout a member: `-> Self`, `other: Self`,
  `[]Self`, `Maybe<Self>`, a local's or a nested lambda's annotation, a struct literal
  `Self { … }`, a constructor `Self(x)` of a `type`, and `Self.seeded(n)`. In `impl Box<t>` it
  is `Box<t>`, and a literal's arguments are inferred as for `Box { … }`. Replaced as the member
  is collected, so it is exactly the type written out.
- **Refused (`lyra-E089`):** `var`/`let mut`, a non-function, a destructuring or constant,
  a `self` that writes its own type, a member with no `self` in a block whose type has no name
  to call it through (a type variable, an array, a tuple), an applied `Self<i64>` (the block's
  type is applied already — write `Box<i64>`), and a block below the top level.
- **Generic targets:** `impl Box<t> { … }` — variables lexical, as a trait impl's. A member
  with no `<…>` list needs none; one that writes a list (`let map<u> = …`) gets the
  target's variables appended after its own, so a turbofish binds what the member wrote
  (and, as for any generic, must give all of them: `<u, t>`).
- **A `where` on the block** (`impl Pair<k, v> where k: Show, v: Show`) bounds the target's
  variables in every member, as if each had written it. A member with no list is given the
  one its signature implies, every variable in order of appearance, since a list is what
  puts a bound in scope. A bound on a variable the target does not mention is `lyra-E031`.
  A member's own `where` on a target variable still needs it in the member's list.
- The block takes no `///` of its own (one above it is `lyra-W017`). The body is required,
  and may be empty.

### Show

`print` and `"${…}"` choose a formatter per concrete type; a type-parameter value needs `where t: Show`:

```lyra
let describe<t> where t: Show = (v: t) -> string => "value ${v}"
```

- Trait and scalar impls are Lyra in `std/prelude/show.lyra`. The operand is rewritten to `v.show()`.
- Recognised **by method** (any in-scope bound declaring `show`); diagnostics suggest `Show`.
- A concrete type with a `show` impl prints through it; printable primitives always use the built-in formatter. `impl Show for Pt { show = (self) => "${self}" }` is refused (would recurse).

### A call's type arguments

Solved from argument types first, then:
- **Turbofish** `f::<i64>()` — positional, declaration order; beats context.
- **Context** (annotation, declared return type, parameter slot) — binds **only variables no parameter mentions**, and only on declarations that declare their `<…>` list. This is what makes `HashMap.with_capacity(cap)` callable. A context reaches the value through an `if`'s branches, a block's tail and a match arm, never a statement inside them: `let q = make()` in a branch of a `-> Maybe<i64>` body is unsolvable, as it is in the body itself. Nor a call's receiver or a field read's object, which are not the value: in `m.flat_map(f).flat_map(g)` under `-> Maybe<string>` only the last call has the context, and the first solves its result from `f`. **Except a method whose result is its receiver** (10/21): when every declaration of the name the file can reach returns the type its `self` takes, as written — a builder's `with_class(self: Node<e>, …) -> Node<e>` — the receiver is the call's value as far as its type goes, and the context reaches it, through any number of such links: `text("Title").with_class("title")` in a `Node<Msg>` view solves `text<e>`'s return-only `e`. A name with any other candidate (`flat_map` changes its receiver's type) keeps the barrier.

### A lambda literal's missing annotations

`(x) => x * 7` takes its missing parameter and return types from the function type its context expects: an annotated binding, a return position, or an argument slot of any call — a function, a trait method (`3.apply((x) => x * 7)`), a method through a `where` bound, a function-typed field. **A generic struct's field is a context too**, for what it states: against `on_change: (i64) -> e`, `(v) => Width(v)` gets `v: i64` before `e` is known, and its return once the body has solved `e`. So is a constructor's payload (`Scope((_) => sheet)` for `Scope((Theme) -> Sheet)`).

A written type reaches a generic value the same way wherever it stands: a field assignment's place (`self.cache = HashMap.new()`), a struct literal's field and its annotation (`let a: Only<i64> = Only { cache: HashMap.new() }`), an array element's typed sibling (`[boxed(), sized()]`), and the receiver of a method whose return settles it (`[[text("a")]].flatten()` as a `[]Node<Ev>`). What a value solves stands: the context fills only what it left open.
- Only blanks are filled; a written annotation wins and is checked.
- A slot type mentioning a variable the call has not solved (the `u` of `(t) -> u`) is left blank for the body to solve; the enclosing declaration's own variable (`(t) -> t` inside `<t>`) is filled in.
- An arity mismatch fills nothing.

### Generic parameter lists

A lowercase type name is a type variable wherever it appears. What a written `<…>` list must agree with depends on what declares it:

- **A binding** (`let f<t> = …`): the list is optional; written, it is authoritative. A signature variable missing from it is `lyra-E031`, a listed one the signature never mentions is `lyra-W013`.
- **A type** (struct, `data`, named tuple, nominal `type`, union): every variable its body mentions must be in its list (`lyra-E031`). A parameter may carry a bound, `struct Bx<t: Tag>`, **enforced at instantiation** (`lyra-E036`) as a function's is; a type-variable argument is left to the enclosing declaration's own bound — the list is how `Box<i64>` gives one a type, so there is no list-less generic type. An **unused** parameter is fine: `struct Id<t> { n: i64 }` is a phantom type. An `alias` takes no list, so its body can mention no variable.
- **A trait**: a parameter no method mentions is `lyra-W013`. A parameter may carry a bound, `trait Holder<t: Tag>`, **enforced at the impl that binds it** (`lyra-E036`) — a trait's parameter has no value until an impl gives it one. A method may be generic in variables of its own (`mapv: (Self, (i64) -> b) -> b`), since there is no method-level list to declare them in. A call solves them from its arguments like a generic function's call — at a concrete receiver, or through a `where` bound, where the solution may name the enclosing function's variables and is specialized with it. One named like the impl's (or the bound receiver's) variable is a different variable. `Self<x…>` is the impl target's head at those arguments: `map: (Self<a>, (a) -> b) -> Self<b>` on `impl Functor for Box<t>` answers `Box<b>`, the receiver solving `a`. The target is either a generic type applied to exactly that many distinct type variables (`Box<t>`, `Pair<k, v>`) or one with exactly that many **holes**, `_`, marking the positions the arguments fill: `impl Functor for Result<_, e>` makes `Self<b>` `Result<b, e>`, `Table<k, _>` varies the last parameter, and `Table<string, _>` fixes the other. No positional convention decides for you — `Result<t, e>` without a hole is refused, as are `i64`, `Box<i64>` and `Pair<t, t>`. A hole is refused anywhere but an impl target, and a holed target refuses a trait whose method writes a bare `Self` (nothing says what fills `_`). A default method may write `Self<…>`: its body is checked with `Self` the abstract head, so `Self<a>` and `Self<b>` are distinct types there and `self.map(f)` resolves through the trait itself. A call through a `where` bound cannot reach a `Self<…>` method: a bare `t` has no head to apply (that would need a higher-kinded variable).
- **An impl** has no written list; its variables are lexical.
- **A `const` parameter** (`let total<const N: i64> = (xs: ref [N]i64) -> i64`) is a
  compile-time integer an array's size is written as. A call solves it from the argument's
  size, as it solves a type variable from the argument's type, and each size gets its own
  specialization. Two arrays sized by one `N` must agree (`the arrays sized by N must be the
  same size, and these are 3 and 2`); a generic may pass its own `[M]t` on to another, which
  settles when the caller is specialized; a `[N]t` may be a local's type and a return type.
  The type must be an integer, the size has to fit it (`<const B: u8>` won't take an array of
  300), and a size written as a name that no `const` declares is `lyra-E031` — a size never
  makes a function generic by being written, as a lowercase type does. A parameter no signature
  mentions is `lyra-E031` too, since no call could solve it.
- **`N` is a value in the body** (11/03), of its declared type: `for i in 0..<N`, `xs[N - 1]`,
  `[7; N]`, in a closure too. It is a number in each specialization and can't be assigned. It
  shadows a module `const N`, and a local `const N` shadows it. `#[v; N]` and `#[v; N + 1]` are
  sized by it, so they have the types `[N]t` and `[N + 1]t`.
- **A size may be arithmetic** (11/03): `[N + 1]t`, `[2 * N - 1]t`, `[N + M]t`, `[(N + 1) * 2]t`.
  It is a sum of integers and integer multiples of names, and two that come to the same sum are
  the same size, so `[N + 1]t` is `[1 + N]t`. One name can't multiply another (`[N * M]t`). A call
  solves a parameter out of it (`[N + 1]t` from an array of 5 gives `N = 4`; `[2 * N]t` refuses an
  array of 3), and two unknowns wait for another argument to settle one (`(a: ref [N + M]t, b:
  ref [N]t)`). A size that comes out negative at a call is refused.
- **A type may take a `const` parameter** (11/03): `struct Ring<t, const N: i64> { items: [N]t }`,
  and `tuple`, `data` and `type` the same. Its argument is a size: `Ring<i64, 8>`, `Ring<i64, MAX>`,
  `Ring<t, N>`, `Ring<t, N + 1>`, and a type in that position is refused, as a size is in a type
  parameter's. `Ring { items: #[1, 2, 3] }` solves it from the field. Two sizes of one type are two
  types. **`impl Ring<t, N>` introduces `N`**, as it does a lowercase `t`, and every member's body
  reads it, a trait impl's too; if the module itself declares or imports a `const N`, the block
  means that one size instead. A trait takes no `const` parameter yet.
- **A module `const` sizes an array anywhere a type is written** — `[MAX_BYTES]u8` beside
  `const MAX_BYTES: i64 = 8` is `[8]u8`, in a parameter, a return type, a local, a struct
  field or a payload. The `const` is one the module reaches (its own, an import, the
  prelude's) whose value is a non-negative integer literal, or another such `const`; one
  computed (`3 * 4`) or negative is `lyra-E031`, saying so. A binding's own `const N`
  shadows a module `const N` inside it, and a written sum folds (`[MAX * 2 + 1]u8`). Pass a large
  array as `ref [N]t`, which borrows rather than copies. Not yet: a `const` in a trait's list,
  a turbofish value (`f::<64>`), and a `const` whose initializer is computed.

### Local generics

`let idf<t> = (a: t) -> t => a` inside a function is a full generic (turbofish, `where` bounds), may capture enclosing bindings, and may nest inside generic functions at any depth, mentioning outer type variables. Emitted as one closure per instantiation; a lambda calling it captures those closures (a captured `var` is read as at the declaration). Not a value: passing `idf` as a function is a type error.

**A lambda whose signature names only the enclosing function's type variables is not generic**: `(it: e) -> Pt<e>` inside `lay<e>` is an ordinary closure, its `e` fixed in each of `lay`'s specializations, and a call to it solves nothing. (Until 10/27 such a call was solved as generic, and the backend emitted the lambda with no environment: "unbound identifier" at its first capture.)

### Calling on a type name

**`Type.name(…)` calls a member of `impl Type { … }` with no `self`** (11/03):

```lyra
impl Dice {
  pub let seeded = pure (seed: i64) -> Dice => Dice { state: seed }
  pub let roll = (self: mut) -> i64 => { … }
}
var d = Dice.seeded(42)
```

It is a top-level function under a name of its own, and a call is the direct call it stands for: generics, defaults, `pure`, `unsafe` and `pub` all mean what they mean on any function.

- **The type is what the call means**, not its spelling. `alias D = Dice` makes `D.seeded` the same function, whichever name the block or the call wrote, and `a.Dice.seeded` and `b.Dice.seeded` are two. Reach is a method's: `pub`, in a module this file imports in any form, in this file's own module, or in the prelude. Its name is not in scope bare, so `seeded(42)` is undefined and two types may each declare a `new`.
- **A generic target solves as a generic function does**: `impl Box<t> { let of = (v: t) -> Box<t> => … }` gives `Box.of(5)` a `Box<i64>`, and `let b: Box<i64> = Box.empty()` takes `t` from the context. A turbofish goes after the name, and binds the member's own list: `Box.of::<i64>(5)`. `Box::<i64>.of(5)` does not parse.
- **Any type with a name**: `impl string { let dash = () => "-" }` is `string.dash()`. A type variable, an array and a tuple have nothing to write before the dot (`lyra-E089`).
- **A value of the name wins nothing it did not win before**: `data Unit = Unit` leaves `Unit.code()` a method call on the value unless the type declares a `code`, and a `const IO` leaves `IO.abs()` a call on the constant. A local or parameter named `string` shadows the builtin.
- **As a value**: `let f = Dice.seeded`, `xs.map(Dice.seeded)`. A generic one is refused, having no one signature to hand over; wrap the call in a lambda.
- **A trait function, at the impl the type names**: with `impl Zero for Vec2`, `Vec2.zero()` is `Zero::zero()` with nothing left for the context to say. An `impl` block's function of that name comes first. Only a trait method with no receiver is reached this way, since `v.area()` already says what `Shape.area(v)` could. A generic target names its head and no one impl, so the arguments come from the context, which must be that type: `let b: Box<i64> = Box.zero()`.
- **Refused, `lyra-E035`**: a type with no such function, the message naming a method (`roll takes self`) or free function of the name where there is one; a private function from another module; two declarations of one type's name through an alias; a type as a value (`let x = Dice`, `Dice.state`). A trait gets its own message, since `Trait::method(…)` is the form.

### Calling without a receiver

A trait method whose first parameter is not `Self` (`zero: () -> Self`, `from_json: (JsonValue) -> Result<Self, string>`) is called as `Trait::method(…)`, and its impl is chosen from **what the result is used as**: the declared return type is unified with the context (`let port: i64 = FromJson::from_json(v)` picks the `i64` impl), or, failing that, with an argument whose parameter mentions `Self`. With neither there is nothing to choose by, and the call is refused naming the fix (an annotation). Inside a generic body the result may be a bound variable (`required<t> where t: FromJson`), and the call is then abstract, specialized with the body. A context does not reach through a method chain, so write `let decoded: Result<t, string> = FromJson::from_json(v)` and continue from `decoded`. A bare literal receiver on the ordinary form (`Pair::pair(1, 2)`) dispatches at the literal's default width.

### `?`, `From` and the context

- `?` propagates a `Result` from a `Result`-returning function and a `Maybe` from a `Maybe`-returning one, never across kinds (`ok_or`/`ok` convert). Across **error types** it applies a declared conversion: `parse_json(text)?` inside `-> Result<_, ConfigError>` runs `impl From<JsonError> for ConfigError`'s `from` on the error before propagating it. `?` knows both types, so the impl is found by a direct lookup — matched on the trait argument as well as the target, so a type may be built from several sources, one impl each. No impl is refused naming the one to write; `map_err` is the one-off spelling. The `from` runs on the failure path, so its effects are the `?`'s (a `pure` function refuses an impure conversion), and it takes the error by plain value (`own`/`ref`/`mut` are refused).
- **The context reaches through `?`**: what is wanted of `make(1)?` is the payload, so `make(1)` is inferred wanting `Result<payload, E>` (or `Maybe<payload>`), which is what solves a callee's return-only variable — `let port: i64 = required(json, "port")?` needs no turbofish.
- **The context settles what the arguments leave open.** A type variable only a lambda literal's return or an untyped literal reaches is bound from the call's context before they are: `b.map((x) => 200)` under `-> Box<u8>` gives the lambda a `u8` return and narrows the literal. A typed argument still wins, and a mismatch is then that argument's. A constructor's payload takes its slot's type from the construction's context: `Err(Zero::zero())` under `Result<i64, string>` infers the payload wanting a `string`. **At any depth**: `Some(Ok(5))` under `Maybe<Result<i64, string>>` settles the inner `e` too, and checks and narrows the inner payload (until 09/28 the nesting was refused, annotation or not). With no context at all the open parameter stays open — see todo.md.
- **A literal waits for what its argument's siblings solved**, inside a tuple or array as
  well as bare: `count.min(80)` on a `u8`, `m.unwrap_or([])` on a `Maybe<[]i64>`, and
  `t.unwrap_or((0.5, "x"))` on a `Maybe<(f32, string)>` — the receiver binds the variable,
  the literal adopts it, narrowed and range-checked there (`(300, "y")` against `(u8,
  string)` overflows). Only a variable nothing else bound takes the literal's default.
- **…except where a lambda's parameters need it.** A variable an unannotated lambda's
  parameters are typed by, which nothing with a width bound, takes the literal's default
  before the lambda is checked: `apply(5, (x) => x)` and `fold(xs, 0, (acc, x) => acc + x)`
  give `x` and `acc` an `i64`. A context still comes first (`let a: u8 = app(250, (x) => x
  + 5)` is `u8` throughout), and a variable only the lambda's *return* reaches still waits
  for it.
- **A construction compared with `==`/`!=` takes the other operand's type**, as an
  annotated binding gives it one: `m == Some(0.4)` on a `Maybe<f32>` builds a
  `Maybe<f32>`, and `r == Ok(7)` on a `Result<u8, string>` narrows the `7`. One that cannot
  fill it is still the mismatch (`m == Some("x")`: `Maybe<f32> and Maybe<string>`).

### Safe navigation (`?.`, `?[`) and `??`

`m?.x`, `m?.f(a)` and `m?[i]` read through a `Maybe`: `None` stays `None`, and a `Some` has the access applied to its payload. `m ?? d` is the payload or the default `d`, evaluated only on `None`. Together: `person?.pet?.name ?? "no pet"`.

- **Each `?.` reads through one Maybe** (Kotlin's rule, not Swift's chain-wide short-circuit), so every link says it: `m?.name?.len()`, where `m?.name.len()` is a `.len()` on a `Maybe<string>` and refused with that advice.
- **A result that is already a Maybe is not wrapped again**: `m?.age` on an `age: Maybe<i64>` is a `Maybe<i64>`. Inside generic code a `t` field is wrapped even when `t` is later a Maybe, as Swift's generics do.
- **A method call's arguments are evaluated only on `Some`**.
- **`??` unwraps; `a.or(b)` does not**: `m ?? d` needs `d` of the payload's type and answers it bare, so laying one optional setting over another — `self.color ?? base.color`, both `Maybe<u32>` — is refused. `a.or(b)` (prelude) is the first of two Maybes that holds a value, still a Maybe.
- **Only on a Maybe** (`lyra-E083`): on a value that is always there, write `.`; on a `Result`, `?.` does not propagate — convert with `.ok()`, or propagate first with `(r?).x`. `?` (propagate) and `?.` (navigate) are different operators; `?.` is one token, so `f()?.x` is never "`?` then `.x`".
- **A desugaring**, done by the collector: `match m { Some(v) => __optional_chain(v.x), None => None }`, the prelude's `__optional_chain` being identity on a Maybe and `Some` on anything else. Unimplemented until 09/29 (it parsed, and failed in the typechecker and backend).

---

## 5. Effects

`pure`, `det` and `noalloc` are **written** bounds a caller relies on; the compiler also infers the same facts whole-program.

- **`lyra-W018`**: a top-level function or trait-impl method with no observable effect that does not say `pure`. Nothing is refused: a `pure` function may call an unannotated one inferred clean. The bound decides **where blame lands** when an effect is later added — at the `println` in a marked helper, versus at the `pure` caller of an unmarked one.
- Only `pure` warns (`det`/`noalloc` candidates are too common to be useful). Not warned: inline closures, `main`, impl methods whose trait declares the bound. No `#[allow]` exists.
- **`@vouched` asserts the bound rather than having it checked** (11/16), as `unsafe extern
  pure` does for C: on an `unsafe` function declaring `pure`, `det` or `noalloc` (else refused
  where written), its body is not walked for the bound, and a call costs what the bound says —
  `pure` callers included (`ast.LambdaExpr.Vouched`). For an effect no caller can see though the
  checker would charge it: memory filled on first use and only read after, as Vega's Genesis
  maps unpack into RAM through `<map>_cells` the first time a `pure` collision test reads them.
  **`unsafe pure` without it is checked** like any `pure` (`std.ffi`'s `data` is written so).
  The backend gives `pure` no meaning (no `readnone`), so a vouched function's write is never
  dropped.
- On a **trait-impl method** the advice is to bound the **trait**, not the impl: a
  `where t: Trait` call is scored against every impl, so only the trait's bound is
  something a generic caller can rely on — and an impl inherits it, so writing it there
  satisfies every impl at once. Marking the impl alone is still offered, being the smaller
  commitment for a method reached only by direct dispatch.
- **A bound declared on a trait method is a contract, and an abstract call relies on it.** `trait Speak { pure say: (Self) -> i64 }` obliges every impl — and any default body — to be pure, reported at the impl that breaks it; in exchange, a `pure` function calling `x.say()` through `where t: Speak` is clean without consulting the impls at all. **With no bound declared there is nothing to rely on**, so the same call is scored as the join over every impl in the program: pure only if all of them are. That fallback is whole-program rather than modular, and the difference shows: until 09/22 the join ran even where a bound was declared, so one impure impl in *your* module made a library's `pure` generic fail to compile — on the library's line, for a type the generic was never instantiated at. A declared bound is how a library stays correct regardless of what implements its traits.
- **A call whose callee has no name is charged every effect.** `fs[0](n)` and `pick()(n)`
  cannot be resolved to a declaration, so `pure` refuses them and asks for a name or a
  parameter, either of which can be checked; a lambda literal called in place is the
  exception, judged by its body. Until 09/22 these were charged nothing at all, and an
  effect reached through one escaped a `pure` function. **A named local function value
  counts as nameless**: a `for` variable over functions, a destructured name or `let h = f`
  is charged every effect even when its type says `pure`, because a function type's bound
  is checked only where a function is passed straight to a bounded parameter — `[noisy]`
  reaches a `[]pure () -> i64` unchecked. **A bounded parameter is not a value of that kind,
  from a closure either**: `(v) => g(v)` inside a function taking `g: pure (i64) -> i64`
  costs what `g`'s bound permits, as the function's own `g(v)` does, since whoever supplied
  `g` was held to it, and handed on bare to a bounded parameter it satisfies what its bound
  says (until 10/27 the closure's call was charged every effect). **A binding of the same name
  anywhere in the function's body hides it**, at every use, before the binding too: `let g =
  noisy` is a function value like any other, called or handed on (until 11/01 the function's
  own uses still took the parameter's bound, and a `pure` function ran `noisy`). A whole-value
  alias from the body's own `match` (`match f { g => g(1) }`, a multi-clause function's renamed
  parameter) is the parameter.
- **A construction takes the weaker bound its context declares.** A function with a stronger
  bound is usable where a weaker one is declared, and so is one wrapped fresh: `Some(f)`, `f` a
  `pure (i64) -> string`, is a `Maybe<(i64) -> string>` in a field, argument or binding
  declared so. A value already held keeps its type — a `Maybe<pure F>` binding is not a
  `Maybe<F>` — since through a `shared` alias the weaker type would let an impure function be
  written where the other holder reads a pure one. Until 10/27 a field refused the fresh one.
- **A parameter's storage flavor is concrete even when unwritten, and a call across the
  `shared`/stack boundary is refused** (`lyra-E018`). A *binding* is polymorphic — `let q: E = s`
  inherits the flavor and the value is unboxed for it — but a function is compiled once and
  its parameter has one representation, so there is nothing left to inherit from at a call.
  Two positions stay polymorphic and are not refused: a **construction** (including a
  `match` or `if` whose arms are constructions) has no flavor of its own and takes the
  parameter's, and a **generic** parameter takes whatever the instantiation binds. Until
  09/23 the crossing was neither coerced nor reported: a `shared` argument in a plain
  parameter trapped, and a plain one in a `shared` parameter segfaulted.
- Effect classes referenced elsewhere: `EffectInput` (stdin, `program_arg*`, `read_key`, `wait_for_key_ms`, `terminal_size`), `EffectOutput` (`set_raw_mode`; `det`-legal), `EffectRand` (`random_seed`), `EffectTime` (`wall_clock_nanos`), `EffectMut` (a write the caller sees; `det`-legal). `det` permits output.
- **`EffectMut` is charged the same way whichever spelling writes**: `xs[0] = v`, `p.x = v`, and the mutating builtins `push`/`push_utf8`/`push_from`/`reserve`/`clear`. Through a `mut` parameter or a capture the write escapes and `pure` refuses it; on a local it does not and `pure` is fine. The builtins were exempt until 09/22, so `xs[0] = v` was refused from a `pure` function while `xs.push(v)` was accepted — and W018 *suggested* `pure` for a function whose only effect was the push.
- **A call to a function that writes through its `mut` parameters is charged by the arguments**, as if the caller wrote to each itself: `bump(c)` on a `var c` the caller declared (or a field or element of one) is free, so a `pure` function may call it; a capture cannot be one (`lyra-E024`); and on the caller's own `mut` parameter it passes the write on, to be charged at the caller's call sites in turn. The `mut` receiver of a trait method (`mut Self`) or an `impl` block's member (`self: mut`) is such a parameter. The function that writes is still not `pure` itself — its write reaches its caller — so helpers that advance a decoder stay unmarked under a `pure` entry point. Until 10/16 every such call was an effect, which kept `pure` off LZMA and `std.rar`.
- **A local that shares a binding's buffer is that binding, for a write.** `var all = xs` shares `xs`'s buffer, as does a local set to a struct or tuple holding an array (`var c = Cursor { data: data, … }`), a field of one (`var items = b.items`), or a `for` element over an array of arrays; so `all.push(99)` is a write to `xs`, and a `pure` function may not make it. Like a `mut` parameter's write it is charged **where the call is**: a caller passing its own fresh value — a clone, a literal, a local array — stays pure; one passing its own parameter passes the write on. Only a write landing **inside the buffer** escapes: `c.at += 1` writes the local's own copy of the struct, where `c.data[0] = 9` or a callee pushing onto `c.data` does not; and only a literal's parts that themselves share a buffer alias — `var kept = [path]` is a new array, sharing only what its elements hold. A copy (`[...xs]`) shares nothing. A call returning its argument is not followed.

---

## 6. Modules and Documentation

### A module is a file or a directory

`std.prelude` is `std/prelude.lyra` **or** every `*.lyra` directly in `std/prelude/` — identical semantics (one path, namespace, scope), so splitting a file changes nothing (overloading, `pub` and shadowing are keyed on the module).
- Every file in a module directory must declare the module; a single-file module needs no header.
- A subdirectory is a child module. Both forms in one root is an error — a directory counting
  as a form only when it holds a `.lyra` file directly: one of no source beside the module's
  file (a game's art, named as its `assets` module is) is not the module, and the file is.
- Compiling one file of a multi-file module brings its siblings.
- **Declaration order is the reader's.** A function may read a top-level `let` or `var` declared below it, as it may call one: an unannotated binding read before the pass reaches it is checked there and then (`typechecker_on_demand.go`), so the read has the binding's type. Until 10/19 only an annotated binding or a plain literal had one there; anything else read untyped, and ownership — which asks the type — stored a global struct into a construction without a retain.
- **The entry point is the entry file's `main`.** A `main` in an imported module is an ordinary private function of that module, and never runs on its own: until 12/07 the program's entry was the first top-level `main` the compile met, and imported modules come first, so a library's scratch `main` (`std/svg/render.lyra`'s) ran in place of every importing program's.
- **`pub` is a top-level modifier.** On a binding inside a function body it is `lyra-E081`: `pub` exports a name from its module and a local binding has none to export. It was accepted and ignored before 09/16.

### Targets (`lyra.toml`)

A program is compiled **for** something: the host (the default — an operating system, a heap,
64-bit arithmetic) or a console. A project names it in a `lyra.toml` in the entry file's
directory or any directory above it; the nearest one wins:

```toml
# a Genesis game
target = "genesis"
```

- **Targets**: `host`, `sms` and `gg` (below), and `genesis` (a 68000 with 64 KB of RAM: no operating system, no heap,
  no floating point). `lyrac` and `lyra-lsp` read the same file, so the editor and the build
  agree; the target is the code's, never an editor setting.
- **`sms` and `gg`** are the Master System and Game Gear: a Z80 with 8 KB of RAM, no operating
  system, no heap, no floating point. `lyrac build` makes a cartridge (`.sms`, `.gg`) with our own
  LLVM Z80 target (`tools/llvm-z80.sh`, `$LYRA_Z80_LLVM`), linking only what `main` and the
  interrupt handlers reach, into at most 48 KB, or 1 MB with `@banked` tables. `i32` and wider are emulated, and **a `for` keeps
  an `i64` index** in the source; the Z80 target narrows a counter it can bound. A trap ends in a red screen, with no message: a cartridge has no room for the text.
  `lyrac run` refuses, as Sheliak's window does not play them yet.
- **`@banked`** on a `const` table of literals puts it in a ROM bank: the linker chooses one, up
  to 16 KB a table, and the rest of the program keeps the first 32 KB. Using the table selects its
  bank, into the window at 8000. **One bank is in view at a time**, so a reference to one
  table stops being good once another has been used, and copying between two takes a copy in RAM
  between. An interrupt handler may use tables, as the bank it interrupted is put back. Each use
  costs about 80 T-states. On other targets it is an ordinary table.
- **`std.sms`** is their library: `std.sms.vdp` (`init`, `show`, `load_palette`, `load_tiles`,
  `set_backdrop`, `set_cell`, `set_sprite`, `end_sprites`, `wait_vblank`, `send_sprites`,
  `interrupt_each_frame`), `std.sms.pad` (`read`, `held`), `std.sms.sprites` (`clear`, `add`, `show`) and `std.sms.camera`,
  `std.sms.entity` and `std.sms.collision`, named as `std.genesis`'s are so a game reads the same;
  collision is the same answers in 16 bits, so a world is under 32 KB of pixels a side. `std.sms.sound` plays PSG effects, cheaply, and songs, on `std.sms.music`: the bytes `std.chips.music` says for the PSG, in 16 bits, at 10,000–15,000 T-states a tick and 30,000–55,000 a row of a frame's 59,736. One plane, and no sprite flip. `examples/sms/` has small games.
- **`host` means "a program with an operating system"**, and which one is the build's choice,
  not the code's: **`lyrac build --target <platform>`** — `ios`, `ios-simulator`,
  `linux-arm64`, `linux-x86_64`, `macos` (`macos`/`linux` are this machine's processor's) —
  with this machine's platform when none is given. One program builds for each. `run --target`
  runs it there: `ios-simulator` in a booted iOS Simulator, `linux-*` in a Docker container,
  `ios` on a connected iPhone or iPad — an app only, signed with a provisioning profile
  Xcode made for the developer's team. iOS needs Xcode; Linux is linked by `zig cc`
  (glibc 2.36, Debian 12's). `--target` on a `genesis` program is an error: it has no
  operating system to choose. Every platform is 64-bit (LP64). **On iOS a program over SDL3
  is an app** (`<name>.app`, started through SDL so UIKit hosts it) — `std.game`'s games among
  them; it plays in the Simulator as it does on the Mac, frame for frame.
- **`resources = "art"`** names a folder inside the project of files the program reads when
  it runs. `lyrac` puts a copy where the program is — beside the executable, in `lyrac run`'s
  temporary folder, inside an iOS app before it is signed — so a program finds it under its
  own folder (`std.game.screen.load_sprites_file`) however it was built.
- **`save_ram = "8192"`**, on the Genesis alone, is the bytes of battery-backed save RAM the
  cartridge carries (1 to 32768): `lyrac build` declares it in the header ("RA" at 1B0, on the
  odd bytes from 200001), which is how an emulator or a flash cartridge knows to keep it, and
  `std.genesis.save` keeps a game's save there. On any other target it is refused. A modern
  game's `std.game.save` keeps the same bytes in a file.
- **The file is small and strict**: top-level `key = "string"` lines, `#` comments. An unknown
  target or setting, or any other line, is **`lyra-E086`** at the top of the entry file —
  refused, not ignored, since an ignored setting is a program checked for the wrong machine.
- On a target that is not the host, **the program's own code** (not `std.*` or `bindings.*`) is
  checked for what cannot work there, each at the line that does it:
  - **`lyra-E084`** — a call that reaches outside Lyra, however deep: an `extern`, or a builtin
    the backend lowers to libc (`println`, `read_line`, the clock, the terminal, the program's
    arguments). A call into `std.io.read_file` is reported at the call.
  - **`lyra-E085`** — a heap allocation where there is none: a `[]T` literal or comprehension, a
    built string (`++`, `${…}`), a `shared` value, a capturing closure, or a call to a function
    that allocates (`xs.map(f)`). A fixed array (`#[…]`), a plain struct and a string literal
    are free.
  - **`lyra-W026`** — arithmetic on a type the CPU emulates (`i64`, `u64`, `f32`, `f64` on the
    68000), once per function and type. Untyped loop variables over literals are `i64`, so a
    game types them: `for i: i16 in 0..<8`.
- **A callback's effect is reported inside the callback**, at the line that does it, not again
  at the higher-order call it is passed to.
- The check reads the effect inference `pure`/`det`/`noalloc` use: reaching outside Lyra is one
  more effect (`EffectHost`), charged by every `extern` whatever its declared bound — a `pure`
  extern is still host code — and by the host builtins. No bound names it.
- **`lyrac build` for `genesis` makes a cartridge** (`game.bin`), and beside it **its symbol
  map** (`game.bin.sym`: a line a function, `ADDRESS SIZE NAME`, the address in hex — every
  function linked, the local ones LLVM's internalize made too, a Lyra function's name
  `lyra.<module>.<name>`, a generic's instance `$` and its arguments after), which Sheliak's
  `--stats` charges each instruction's time to: the program's IR compiled for
  the 68000 by an M68k LLVM (`tools/llvm-m68k.sh` builds one into `~/Dev/llvm-m68k`, or
  `$LYRA_M68K_LLVM`; a release carries a bundle beside lyrac, `lyrac m68k-bundle`), linked with
  `runtime/genesis` — the vectors, start-up (TMSS, `.data`
  copied to RAM, `.bss` zeroed, interrupts unmasked, `main(0, NULL)`), `memcpy` and friends, `__mulsi3` — and
  compiler-rt's helpers where the program needs them. **A panic, or any CPU fault, turns the
  screen red and halts.** `lyrac run` builds the ROM and plays it in Sheliak (`$SHELIAK`, else
  `sheliak` on the `PATH`), the arguments after `--` going to the emulator. Anything still
  needing the heap or the host at link time is refused by name (a module-level `[]T`
  initializer is the case E085 does not see yet). **`free` alone is not**: a struct holding a
  string, and anything else whose release reaches one, links — `runtime/genesis` defines a
  `free` that faults, and never runs, since without `malloc` every box is static (a literal's,
  its count -1, which a release passes over). `examples/genesis/backdrop.lyra` is the smallest
  one.
- **`std.genesis`** is the console's library, written over `pointer_at` and the volatile
  methods (so it needs nothing the compiler does not already have):
  - `std.genesis.vdp` — `init` (mode 5, 40 cells, SGDK's table layout, every memory cleared,
    display off), `display_on`/`off`, `wait_vblank`, `rgb`, `set_color`, `load_palette`,
    `set_backdrop`, `load_tiles`, `write_vram`, `enable_vblank_interrupt`/`disable_…`,
    `enable_hblank_interrupt(lines)`/`disable_…`, and `set_register` for the rest.
  - `std.genesis.pad` — `init`, `read(port)` for pad 1 or 2, `held(buttons, pad.LEFT)` and the
    button bits: the eight every pad has, and **a 6-button pad's X, Y, Z and Mode** — `read`
    drives TH through the pad's four rises and takes them where it answers the signature, so
    one call reads either pad. Read each pad once a frame: a second read within a millisecond
    finds the eight alone.
  - `std.genesis.save` — `store(bytes)`, `load(into) -> bool`, `erase()`: a game's bytes kept in
    the cartridge's battery-backed save RAM, which `save_ram` in `lyra.toml` declares (below);
    marked, with their length and sum, so `load` tells a save from RAM never written.
  - `std.genesis.text` — a `Font` (a run of glyph tiles in video memory from a character),
    `write(plane, x, y, font, words)`, and a `TextBox` typing dialogue into the window a letter
    every `frames` frames, wrapping at words (`open`, `update(words)`, `advance(words)`,
    `close`), `indent` cells in for a portrait and `top` rows down for a name, `spacing` blank
    rows between lines, and a **frame**: nine tiles, a 3×3 block from tile `frame`
    (`frame_stride` tiles a row), its corners drawn once and its edges and middle repeated — a
    9-patch in cells (a letter takes its cell whole, so the middle is the glyphs' background).
    It is given its words at every call, from the game's `const` tables. `vdp.window_rows_below(n)` puts the window at the bottom.
  - `std.genesis.talk` — a conversation in a `TextBox`: a `const` table of `Line`s (`who`,
    `words`, `portrait`, `then`, and `choices` from `first_choice` in a table of `Choice`s, each
    with its own `then`; `END` ends it) played by a `Talk` — `start`, `update`, `press` (the rest
    typed, then on, or the chosen choice picked), `choose(±1)`, `talking`, `last_picked`, and
    `portrait`/`portrait_at` for the game to draw the line's sprite beside the words, and
    `mask_behind`, which hides the sprites added after it on the box's lines by the VDP's
    sprite masking — a lit (`front`) sprite is otherwise drawn over the window; `name_palette`
    writes the speaker in another palette's colours. Vega's
    dialogue editor makes the tables, and a dialogue's box style as a `Talk` (`<NAME>_TALK`);
    an entity's `near(other, by)` says whether two are within `by` pixels, the reach of a
    talk (Vega's scenes ask it of their player); `std.game.talk` is the same for a modern game, its box's frame a sprite three glyphs square
    (`frame`, `frame_x`, `frame_y`) and its colours tints (`tint`, `name_tint`).
  - `std.genesis.sprites` — a list of `Sprite { x, y, width, height, tile, palette, … }` in RAM:
    `clear`, `add`, and `show` in the vertical blank, which writes the VDP's table with the
    links filled in.
  - Data comes from `const` tables (below), passed whole and by reference —
    `vdp.load_tiles(1, HERO)` takes a `ref [N]u32` of any length (a `const` generic).
    `examples/genesis/walker.lyra` is a whole game on it.
- **`@interrupt(vblank)` / `@interrupt(hblank)`** on a top-level `() -> void` function makes it
  what the console runs on that interrupt, once the program enables it
  (`vdp.enable_vblank_interrupt()`, `vdp.enable_hblank_interrupt(lines)`). One per kind, not
  generic, and never on the host (`lyra-E087`) — a program's own, that is: the standard
  library's `std.genesis.raster` has the horizontal one, so a program importing it has none of
  its own, and checked on the host its module is not refused. The runtime's vector enters through a stub
  that saves the scratch registers, calls the handler — an ordinary function — and returns
  with `rte`; with no handler, the interrupt does nothing. **The vertical blank's handler runs
  with the horizontal interrupt let in** (the 68000's mask at 3), so a long one — music on a
  row — does not hold a raster effect off; a vertical blank coming while its handler still
  runs is run after it, not inside it. So a handler's own VDP writes hold the interrupts
  (`vdp.hold_vblank`), as std's do.
  - **A module-level `var` the handler writes is volatile everywhere** — its every load and
    store in and out of the handler — so `frames += 1` in the handler and
    `while frames < 30 {}` in `main` is correct as written. The set is what the handler's own
    body writes (`=`, `+=`, `&mut`); a variable written only in a function it calls must be
    read with `read_volatile`. `examples/genesis/vblank.lyra` counts frames in one;
    `walker.lyra` shows its sprites from one, and its main loop waits on the count.
- **A `const` holds what can be known before the program runs**: literals, other
  `const`s — another module's through its namespace too (`assets.SCREEN_WIDTH`, 11/11) —
  arithmetic and conversions of them, array/tuple/struct literals of them, and
  **data constructors** — bare (`None`, `Left`) or of a constant payload (`Some(3)`,
  `#[Left, Jump(12)]`). Anything computed at run time is `lyra-E012`.
- **A `const` fixed array of literals is data** (`#[…]`, `#[v; n]`, nested, and of structs
  or tuples of literals — `#[Step { frame: 1, ticks: 8 }, …]`): one constant in `.rodata` —
  ROM on a console — read in place, with an address (`&TABLE[i]`). A table with any other
  leaf (a string, a data value) and any other `const` is inlined at each use, as before.
  Indexing or looping over any module-level array addresses it in place rather than
  copying it to the stack.
- **`embed("path")` is a file's bytes as a `const`**, read when the program is compiled:
  `const THEME_PCM: [N]u8 = embed("art/theme.pcm")` — data, as a table of literals is, for
  what is too large to write as one (a megabyte as hex took 12 s and 1.2 GB to compile; as
  a file, 0.4 s). Its type is `[N]u8`, N the file's length, so an annotation of another is
  the ordinary mismatch. **The path is relative to the source file**, never to where lyrac
  runs, and must be a string literal. Only a whole `const`'s value: anywhere else — a `let`,
  part of a literal — is an error, as is a file that cannot be read.

### Imports

- `import lib.{ listed }` admits `listed` only — no other exports, no types, no traits.
- `import lib` binds `lib.x` and no bare names. An alias binds only its local name. `lib.x`
  reaches a function, a type, **and a `const` or top-level `let`/`var`** (`pad.LEFT`,
  `vdp.SCREEN_WIDTH`) — the last was "no member" until 09/30. **A global reached so is a
  place** (11/11): `lib.queue[0] = v`, `lib.at.x += 1`, `lib.count = 0`, a `mut` argument
  and `&mut lib.count` write the module's own, under its own binding's rule — interior
  writes need a `var` or a `let mut`, a whole reassignment a `var`.
- **And its constructors and types, in every position** (10/29): `shapes.Circle(2)`,
  `shapes.Circle 2`, `shapes.Dot`, `shapes.Pt { x: 1 }`, `shapes.Circle(r) =>`, `let
  shapes.Wrap(v) = b else { … }`, `xs.map(shapes.Circle)`, and as a type `p: shapes.Pt`,
  `[]shapes.Shape`, `collections.HashMap<string, i64>`. **The qualifier says whose**: beside
  this module's own `Circle`, `shapes.Circle` is still shapes', and a qualified pattern is
  refused against another module's type. The member must be `pub`. An all-caps name is a
  constant's or a constructor's alike, bare or qualified (10/30): `lib.RGB { r: 1 }`,
  `p: lib.RGB`, `lib.A(1)`, `lib.LOUD`, `lib.CD(n) =>` are lib's types and constructors and
  `vdp.SCREEN_WIDTH` its constant — a bare `lib.LOUD` is the constructor when lib declares
  one by that name. As bare, an all-caps constructor's payload is parenthesized (`lib.CD 5`
  does not parse).
- `pub extern` exports a foreign function as `pub let` does a binding; a call still needs
  `unsafe` (§8, `extern`).
- **A member imported under another name** (`import lib.{ Box as B }`) is that member under
  the new name in every position — a type inside a declaration too (a field `b: B`, a
  payload, `P<i64>` for a generic one), which was "unknown type" at the original's
  declaration until 10/21. A trait too: `import shapes.{ Shape as Figure }`, then `impl
  Figure for Square`, `where t: Figure`, `trait Solid: Figure` and `Figure::area` all name
  `Shape`, so the impl satisfies a bound written `Shape` in another module (until 11/13 it
  satisfied none). A constructor too, **beside another constructor of its own name**:
  `import sdl.{ Event, KeyDown as SdlKeyDown }` with `import gui.{ Input, KeyDown }` (or a
  `KeyDown` of the module's own) makes `SdlKeyDown` SDL's and the bare `KeyDown` the other —
  each built, matched and typed as its own data type's (refused until 11/24). The original
  name written bare is not the alias's import, as for a type imported under another name.
- Resolution: **own scope → imports → prelude**. Using an export you didn't import names the fix (`add import lib.{ … }`), distinct from a missing `pub`.
- **Every position that writes a type's name takes the rule**: parameter, return type, local annotation, struct field, `alias`. It is one pass over the written occurrences (`TypeRefs`), not a check inside a resolver — until 09/22 it was the latter, and the first two were refused while the last three were not. A type a value merely *carries* across the boundary is untouched: `m.col` on a value from a constructor payload writes no name, so there is nothing to refuse.
- **So does every position that writes a trait's name**: an impl head (`impl Bus for TestBus`), a `where` bound, a supertrait list, a `Trait::method` path. Each needs the trait imported, and each counts as a use of the import (no `lyra-W004`); implementing another module's private trait is `lyra-E028`. A trait reached only by dispatch (`x.area()`, an operator) writes no name and needs only its module loaded. Until 09/28 all four positions resolved an unimported public trait.

### Shadowing

A local declaration of an imported (or prelude) name wins every bare reference in that module and warns **`lyra-W016`** (the prelude's own is `lyra-W012`). A **constructor** is such a name too: `import owner.{ OfMap }` beside this module's `data Tool = … | OfMap` means the module's own everywhere, and warns. A function on a different receiver is no shadow — it overloads, and the import still reaches the other.

**Only a name the import admitted shadows.** `import lib` binds no bare name, so it shadows nothing; `import lib.{ a }` shadows `a` and no other export of `lib`; `import lib.{ a as b }` shadows `b`, never `a`. The shadowed declaration is reached by renaming one side — the local one, or the import (`import lib.{ a as other }`) — since a selective import binds no namespace to qualify through.

**A constructor is a name an import binds.** `import owner.{ OfMap }` lists one, and counts as used wherever it is (`lyra-W004` sees a pattern or a construction); `import owner.{ OfMap as Theirs }` binds `Theirs`, which constructs, matches and unwraps as `OfMap` would, generic ones included. A constructor is also reachable through its type, so one never listed still resolves where the value's type names it (`JsonString(s)` against a `JsonValue`), and **a type listed only for its constructors is used**: `import shapes.{ Tool }` with `Pen(3)` or `Eraser =>` and `Tool` written nowhere draws no `lyra-W004` (11/13), since without it `Pen` is undefined. **Where two types share a constructor name, the bare name means the one the module reaches most nearly**: its own, then one an import lists by that name, then one whose type an import lists, then the prelude's, then one in a module it imports other names from, and only then one merely elsewhere in the program — `import lib` reaches no bare name, so it counts as elsewhere. The alias is the program's spelling: the original name written beside it is not that import's (11/24; until then it resolved too), so beside another `KeyDown` an alias of SDL's leaves the bare name to the other.

**Several modules may export one name**, and a module may re-export a name it imports (`pub let map = (n) => seq.map(n) + 1`). A bare name reaches a module only through its own member list, so the importer chooses; importing one name from two modules is an error, fixed with an alias (`import two.{ helper as other }`) or the namespace.

**Two modules' types of one name are different types**, wherever a value carries one: `let p: Point = two.make()` is refused when `Point` here is not two's, and the message spells them `two.Point` and `Point`. A `data` type too: until 10/29 one was compared by name alone, so another module's `Shape` passed for this one's.

### Documentation comments

`///` documents the declaration below; `//!` documents the module. Body is Markdown, **no `@param`/`@returns`**.

- Recognised headings (case-insensitive, singular): `# Examples`, `# Panics`, `# Errors`. Headings inside fenced code don't count.
- Documentable: top-level `let`/`var`/`const`, `type`, `trait`, `impl`, and members (struct fields, data constructors, trait method signatures, impl methods). Field docs live on the declaration (`TypeDeclStmt.MemberDocs`), never on `types.StructField`.
- **Attachment is adjacency**; an unattached doc warns **`lyra-W017`** (blank line before the declaration, EOF, local `let`, `//!` after the first declaration). Put implementation `//` notes **above** the doc block, never between it and the declaration.
- `//!` goes at file top or directly under `module`; multiple files join in file order into `SymbolTable.ModuleDocs`. `////` is an ordinary comment.
- Surfaced in LSP hover and rendered by `lyrac doc` (Markdown + Starlight frontmatter):

```bash
lyrac doc std/prelude/prelude.lyra -o ../lyra-website/src/content/docs/reference --strict
```

  Flags: `--private`, `--deps`, `--prelude`, `--strict` (fail on gaps). Undocumented public declarations are still listed. `pkg/docgen` renders source syntax, and a test re-parses every generated signature.

---

## 7. I/O and Runtime Builtins

### Environment (`std.env`)

`lookup(name) -> Maybe<string>` over libc's `getenv`. **A variable set to nothing is `Some("")`, not `None`**: POSIX distinguishes set-empty from unset and callers do too (`TZ=`), so collapsing them would make the difference unsayable. Reading only — `setenv` changes a table the C library and every thread share, so a library offering it hands its caller a way to change another library's answers underneath it. Not `pure`/`det`: read once at the edge, as with the clock.

### Console, arguments, files

| API | Kind | Notes |
|---|---|---|
| `print`/`println` | builtin | polymorphic over printable scalars |
| `read_line() -> Maybe<string>` | builtin | strips `\n` (and `\r`); `None` at EOF (distinct from `""`) |
| `line.parse_i64() -> Maybe<i64>` | prelude (`parse.lyra`) | strict: `None` on blank, lone sign, trailing garbage, whitespace, out of range |
| `line.parse_f64() -> Maybe<f64>`, `parse_f32` | prelude (`parse.lyra`) | decimal (`1.`, `.5`, `+1`, `1e-3`), **correctly rounded** (ties to even, any length — Go's `strconv`, bit for bit); strict as `parse_i64`, and `None` for `inf`/`nan`/hex and a value that would round to infinity; underflow is `0.0`, signed |
| `program_args() -> []string` | prelude over `program_arg_count()`/`program_arg(i)` | index 0 is program name; `program_arg` traps out of range; EffectInput. `main` is emitted as `main(argc, argv)` |
| `read_file(path) -> Maybe<string>` | `std.io`, over `extern` `open`/`read`/`close` | `None` if unopenable; no UTF-8 validation; `open` declared variadic |
| `read_stdin()` | `std.io` | shares the chunked reader |
| `sleep_ms(ms)` | `std.io`, over `extern` `usleep` | at least `ms`; half-second steps (POSIX may refuse a second or more); nothing at or below 0 |
| `write_file(path, contents) -> bool` | `std.io`, over `creat` | loops on short writes |
| `append_file(path, contents) -> bool` | `std.io`, over `fopen(path, "a")` + `fileno` | creates if missing; shares `write_file`'s loop |
| `write_stdout(contents) -> bool` / `write_stderr(contents) -> bool` | `std.io`, over `write(1/2, …)` | all of it, short writes retried (`write_file`'s loop) — a stdio server's replies; `print` makes one `write` a piece |
| `remove_file(path) -> bool` | `std.io`, over `unlink` | deletes a file; `false` if it is not there or is a directory; a symbolic link is removed, never its target |
| `write_bytes(path, bytes: []u8) -> bool` | `std.io`, over `creat` | `write_file` for data that is not text (`read_bytes`'s pair); same loop |
| `read_dir(path) -> Maybe<[]string>` | `std.io`, over the `dir_names` builtin | names only, sorted, without `.`/`..`; dotfiles kept; `None` if unopenable, `Some([])` when empty |
| `dir_names(path) -> Maybe<[]string>` | builtin | what libc reported, in its order, `.`/`..` included. A builtin because `struct dirent`'s name offset and `readdir`'s symbol both differ by platform, and Lyra cannot ask which it is on; EffectInput |
| `exists(path) -> bool` | `std.io`, over `access(path, F_OK)` | anything there — a file, a directory, a link to one — without reading it; a link to nothing is `false` |
| `is_symlink(path) -> bool` | `std.io`, over `readlink` | the link itself, not its target (`opendir` follows one); `false` for a missing path, `true` for a broken link |
| `walk_dir(root, keep: (string) -> bool) -> Maybe<[]string>` | `std.io`, over `read_dir` + `is_symlink` | every file beneath `root`, paths `root.join(…)`, sorted depth first (`filepath.WalkDir`'s order); `keep` asked of each entry's path before it is read — `false` skips a file, prunes a directory; never asked of `root`; dotfiles kept unless `keep` drops them; a symlinked directory neither walked nor listed, any other link listed; an unreadable directory beneath `root` listed as a file; `None` when `root` is not a readable directory |

- **Never `open` with flags beyond `O_RDONLY`**: `O_CREAT`/`O_TRUNC`/`O_APPEND` differ between macOS and Linux (only `O_RDONLY` = 0 is portable). Spell the combination with something portable instead — `creat` for overwrite, an `fopen` mode string for append. `examples/todo.lyra`, `examples/word_freq` show the shapes.

### Terminal

| Builtin | Effect | Behaviour |
|---|---|---|
| `set_raw_mode(on: bool)` | Output | echo/line-buffering/signals off; saves original termios on first enable, restores it on disable |
| `read_key() -> Maybe<rune>` | Input | one **code point**; no escape decoding (arrow = ESC, `[`, `A`); `None` at EOF |
| `terminal_size() -> (i64, i64)` | Input | **(columns, rows)**; 80x24 with no window |
| `wait_for_key_ms(timeout) -> bool` | Input | readable within timeout; closed fd reports readable; negative clamps to 0 |

- ANSI output is plain `print` (`\e` = `\x1b`). Everything above these four is Lyra in `std.tui`: `frame.lyra` (row-level diff, one cursor move per consecutive run), `box.lyra`, `status.lyra` (`status_bar`/`status_split`).
- **Mouse** needs no builtin, but must use **SGR mode** (`\e[?1006h`); X10's raw bytes break `read_key`'s decoding past column 95.
- **`std.tui` coordinates are 0-based** (`MouseEvent.col/row`, `move_to(col, row)`); only `mouse_event` and `move_to` convert.

### Randomness

`random_seed() -> u64` is the only builtin; `std/prelude/rand.lyra` has `Rng.seeded(seed)`, `Rng.from_entropy()`, `rng.next_u64()`, `rng.below(bound)` (half-open, unbiased via rejection), `rng.between(lo, hi)` (inclusive), and ambient `random_below`/`random_between`. xorshift64* — **not cryptographic**. A seeded draw is `EffectMut` (so `det`-legal); anything reaching `random_seed` is `EffectRand` (`det` refuses).

### Float math

- `floor`/`ceil`/`round` → **i64** (the fix for refused `i64(x)` on a float). Out-of-range or NaN **traps**; the check is dropped where the compiler proves the value finite and in range (`(f64(i) / 10.0).floor()` for a `u8` `i`).
- `log`, `log2`, `log10`, `sqrt`, `exp`, `exp2`, `sin`, `cos`, `tan`, `asin`, `acos`, `atan` → the receiver's own width (builtins; no libm access otherwise). `x.pow(y)` and `y.atan2(x)` take one argument of that same width. Angles are radians. Out of domain gives IEEE values (`log(0)` = `-inf`; `sqrt(-1)`, `asin(2)` and a negative base to a fractional power are NaN; `exp` overflows to `inf`).
- **`std.math`** has the constants (`PI`, `TAU`, `HALF_PI`, `E`, `SQRT_2`, `LN_2`, `LN_10`, `LOG2_E`, `LOG10_E`, `PHI` — all `f64`, so `f32(PI)` narrows) and the `f64` functions the builtins make writable: `to_radians`, `to_degrees`, `sinh`, `cosh`, `tanh`, `hypot`, `cbrt`.
- **Either spelling**: `5.0.sqrt()` or `sqrt(5.0)`, `2.0.pow(10.0)` or `pow(2.0, 10.0)` — the free form takes its receiver from the first argument and is desugared onto the method form. A declaration of the name wins over the builtin, as it does in member dispatch. `sqrt()` with no argument has no receiver and is an undefined function.
- **A `const` initializer may call them** (`const PHI = (1 + 5.0.sqrt()) / 2`), over a constant receiver and constant arguments. A numeric `const` is inlined as its value *expression* (one holding an array or other managed value is built once instead), so the number is produced by the optimizer folding the call — at `-O0` nothing folds and the call survives at each use site. A declaration shadowing a builtin's name makes the initializer a function call and is refused (`lyra-E012`). **`sqrt` is the only one whose folded value is portable**: IEEE 754 requires it correctly rounded, while a folded `exp`/`log`/`sin`/`pow` is the *build host's* libm answer, which a cross-compile can differ on in the last place.
- `x.to_fixed(places)` (`std/prelude/format.lyra`): fixed decimals, never scientific. `print` writes the shortest round-trip form.

### Clock

`wall_clock_nanos() -> i64` = `clock_gettime(CLOCK_REALTIME)`; everything else is prelude. `EffectTime`, so `pure`/`det` refuse ambient reads; pass a timestamp as a parameter instead.

---

## 8. FFI and Unsafe

### `extern`

`[pub] [unsafe] extern [pure det noalloc] name: (p: T, …) -> R` declares a C function; the
compiler checks each type crosses (`pkg/backend/FFI.md` has the table and the backend side).
- **A call needs `unsafe`** (`lyra-E011`), always — `unsafe` before `extern` asserts the bound,
  not that the call is safe.
- **A C callback** is a function type in a parameter position (refused as the result). The
  argument must be a **top-level function** (`lyra-E066`): a lambda, a closure, a local — even
  one shadowing a top-level name — or a *parameter* has no single code pointer to hand over.
- **Private to its module** unless `pub`: two modules may each declare `extern abs`. A module
  usually exports a Lyra wrapper over one, where `unsafe` stops; **`pub extern`** is for the one a
  wrapper cannot stand in for — a function taking a callback, since the wrapper's parameter is not
  a top-level function. The importer calls it in `unsafe` with its own top-level function
  (`bindings.imgui`'s `set_redraw`). Imported as any export, selectively or `lib.name`.

### Raw pointers

| Syntax | Meaning | Needs |
|---|---|---|
| `&x` | `^T` | `unsafe` |
| `&mut x` | `^mut T` | `unsafe`; **x** mutable |
| `p^` | read | `unsafe` |
| `p^ = v`, `p^.x = v`, `p.offset(i)^.y = v`, `p^.n += 1` | write | `unsafe`; nearest deref through `^mut T` (`lyra-E061`) |

- `unsafe { … }` block or `unsafe` function (`lyra-E011`); does not cross lambda boundaries. The block is its body (has a value; scopes its bindings), and an operand wherever a value is: `unsafe { p^ } * 2`, `-unsafe { p^ }`, `unsafe { f() } != 0`, `!unsafe { p^ }`. Calling an `unsafe` function also needs it.
- `^mut T` may be copied into a `let`; `^T` may point at a `var`.
- `p^ = v` **releases** the old value (as `xs[i] = v` does). Match-arm / `if let` bindings borrow, so `&mut s` and `h.s = v` on them are refused, as reassigning them already is (`lyra-E025`) — copy into a binding first.
- `&mut` on a closure-captured binding is **`lyra-E024`** (captures are by value), as is passing one to a `mut` parameter. Watch for `s.with_cstring((p) => f(p, &mut size))` — take the pointer outside. `&n` is fine.
- Only storage has an address: `&f()` is `lyra-E059`; `^` on a non-pointer is `lyra-E060`.
- **A binding a raw pointer may point into lives to the end of its scope**, not to its last use: its address taken (`&xs[0]`), or named in a call whose result carries a raw pointer (`xs.data()`, `s.cstring_ptr()`, a program's own `first_of(xs)`, a `CBuffer` a function returns; 11/02). So the pointer can be read on a later line, and C can keep it past the call that received it, until a later one. **What such a binding borrows from lives as long**: a comprehension clause's or `for` loop's element keeps its source, and a `match` arm's, `if let`'s or destructuring `let`'s binding the value it takes apart — `[c in strings | unsafe { c.data() }]` keeps `strings` (11/11). **So does a temporary such a binding's initializer made**: `let p = unsafe { word(7).cstring_ptr() }` keeps `word(7)`'s string to the end of `p`'s scope, where until 11/11 it was freed at the `;`. Past the scope's end, or a `push` that reallocates, it dangles; and so does a temporary under a pointer *reassigned* (`p = word(8).cstring_ptr()`), which lasts its statement.
- Arithmetic is `p.offset(n) -> ^T` only (elements, signed, preserves mutability). No `p[i]`.
- **`p^` given to a `ref` parameter lends what `p` points at, in place** (11/16), as a binding
  is lent — `unsafe { p^ }` too: `total(unsafe { view()^ })` reads the array through the pointer,
  where it was copied first (onto the 68000's stack, 7 KB for a map). A write through another
  pointer during the call is seen through the `ref`. `TestExec_ARefThroughAPointerIsLentInPlace`.
- **`p.address() -> u64`** is the pointer as a number, in bytes — what hardware is told about
  memory (the Genesis's Z80 plays a sample from the cartridge at its address); `pointer_at`
  takes it back. It reaches nothing through the pointer, so it needs no `unsafe`.
- **`xs.push_from(p, n)`** appends `n` elements read through `p: ^T` to the `[]T` `xs`, growing
  once and copying once — the C buffer a library hands back (pixels, samples, file bytes) into an
  array Lyra owns. `unsafe` (`lyra-E011`): nothing checks that `n` elements are readable. `T` must
  have a C layout (`lyra-E063`: a number, `rune`, a pointer, or a struct, tuple or fixed array of
  those), since the copy is of bytes — a reference would be duplicated without a retain, and
  `bool`'s bit is not C's byte. `n` is an `i64`; `0` does nothing whatever `p` is (C's `(NULL, 0)`);
  a negative `n`, or a null `p` with a positive `n`, traps. `p` may point into `xs` itself. The
  copy is the array's: C rewriting or freeing its buffer afterwards does not reach it.
- **`nullptr`**: safe (no `unsafe`) along with `==`/`!=` on pointers. Untyped with **no default** — context must pin the pointee (annotation, parameter, return, other side of `==`), else **`lyra-E069`**. Fills `^T` and `^mut T`; a mismatched pair pins to immutable. No `<` on pointers. `let nullptr = 5` is **`lyra-E070`** (collector).
- **`port_read(port) -> u8` and `port_write(port, value)`** are a Z80 console's `in` and `out`, as
  the 68000 has none and reaches its hardware through `pointer_at`. Both are `unsafe`, every operand a
  `u8`, and the program must be built for `sms` or `gg`. **`port_write_bytes(port, bytes, count)`** is
  its `otir`: `count` bytes from a `^u8` (0 meaning 256) at 21 T-states each, too fast for the VDP
  while the display is showing.
- The ways to make a pointer are `&`, `nullptr` and **`pointer_at(address)`** — a pointer to a
  fixed address, for a console's hardware registers (`0xC00004` is the Genesis VDP's control
  port). It is typed as `nullptr` is: untyped, pinned by its context (`let control: ^mut u16 =
  unsafe { pointer_at(0xC00004) }`, a return type, a parameter), `lyra-E069` when nothing pins
  it; it needs `unsafe` (`lyra-E011`); the address is any integer (a literal is `u64`).
- **`p.read_volatile()` / `p.write_volatile(v)`** read and write exactly as written: never
  merged, dropped or reordered against another volatile access. A hardware port needs it —
  two writes in a row to the VDP's control port are two commands, and plain `p^ = v` twice
  would let the optimizer keep only the last. `unsafe`; a write needs `^mut` (`lyra-E061`);
  the pointee is a scalar (a number, `bool` or pointer — a register is one). For `pure`, a
  volatile write is a mutation and a volatile read is input (the value can change with
  nothing in the program writing it).
- **A context reaches into `unsafe { … }`** as into any block: `let p: ^u8 = unsafe { nullptr }`
  pins (it did not until 09/30).

**`std.ffi` helpers** (`unsafe` appears once in the library, not at call sites; *`unsafe` marks handing a pointer out to keep, not lending one for a call*):
- `CBuffer { ptr, len }` with bounds-checked `buf.get(i)`.
- `s.cstring()` — NUL-terminated `[]u8`; bind it to use its pointer past the statement.
- `xs.data()` / `xs.data_mut()` (`mut` receiver) — base address, no copy; trap on empty; dynamic arrays only.
- `with_cstring(s, f)` (`pure noalloc`, not `unsafe`), `with_cstrings(a, b, f)`.
- `is_null`, `to_maybe` — convert C's NULL convention to `Maybe` after the `extern` (a `Maybe` cannot cross: `lyra-E063`).

### Unions

`union` is an **untagged C union** (e.g. `SDL_Event`), distinct from `data` (tagged).
- All members at offset 0; size = largest member rounded to alignment (a `padding[128]` member counts).
- Reading a member is `unsafe` (`lyra-E011`).
- A literal names exactly one member (`Ev { kind: 7 }`); the rest is **zeroed**.
- Every member needs a C layout (`lyra-E071`; arrays and structs allowed — wider than `lyra-E063`). Hence a union owns nothing managed.
- No equality; no `readonly` or default on members (`lyra-E072`). Self-reference is `lyra-E014`.
- Crosses by value or pointer. Proof: `TestExec_UnionAgainstSDL3` (headless; skips without SDL3).

### Aggregates at the C boundary

A struct, union, tuple or fixed array crosses **by value**; a `data` type never does (its tag has no C type).
- Layout matches C; the per-target calling convention comes from **`pkg/abi`**, verified against clang for every shape, target and position. Targets disagree (e.g. `{i32 × 4}` is `[2 x i64]` on aarch64 but two `i64` parameters on x86-64 SysV; `{double × 3}` is registers vs. memory).
- On a target with no classifier the **backend** refuses by name; `lyrac check` answers the same on every machine.
- **The attributes go on the call site, not only the `declare`** (`byval`, `sret`): a call site's own attributes are what lower it. Dropping them passed a MEMORY aggregate's address in a register to a callee expecting a stack copy — a crash on x86-64, invisible on aarch64, where such an aggregate is passed as a plain pointer anyway (09/20).
- `examples/raylib/basic.lyra` is the proof.

### `@must_release(fn)`

On a `struct` or a nominal `type` (`@must_release(close_fd) type Fd = i32`): the value names a foreign resource released by `fn`. A binding leaving scope without that call is **`lyra-W022`**. Lyra has no destructors (would break `pure`/`det` and cross FFI ownership).
- **A borrow is not a discharge**; only passing to the named function discharges. Passing to an `own` parameter, returning, or storing untrackably (pushing into an array, or assigning to a module-level `var`, included) is an escape.
- **A helper that releases is a release.** Passing to a parameter the callee releases — calls the release function on, directly, through a `match` payload (`Some(p) => close(p)`), or via another such helper — discharges, as the named function does. Inferred from the body, not declared. A helper that returns or stores its parameter does *not* release it, so its caller is still warned.
- `Maybe<Sound>` carries the obligation; the unwrapping alternative that sees the value must discharge. Tracked: `match` arm, `if let`, `let … else`, destructuring `let` (incl. `let Some(v) = load_sound(p) else { return }`).
- **A name a pattern binds owes what its own type carries** (11/15): `let (snd, n) = pair(1)` holds `snd`, each resource of a tuple is its own, `Some(Sound { id })` gives `id` nothing, and of a held binding's alternatives only the one binding its resource type is a view of it. A name inside `w @ Some(s)` is a view of `w`: releasing `s` releases `w`'s.
- Field reads are borrows, and so is **a value chosen from what is already held** (11/02): an `if`, `match`, `??` or block with some path ending in an outer binding or a stored place, as a `match` scrutinee or a `let`'s value (`match if c { a } else { b } { Some(x) => draw(x), … }`, `let t = if c { h.a } else { h.b }`). A release there could be a double free. A name bound inside is judged by what bound it, so `match load(1) { Some(v) => v, … }` still acquires.
- Warning, not error (under-reports: a release on any branch counts; no `#[allow]`).
- On a `struct` or a nominal `type`, the only attribute a `type` takes (another is refused). Not on `data`, which is Lyra's own value. `bindings/raylib`'s `Sound` and `Wave` use it.
- **`@borrowed` on a function** says the resource it answers is someone else's: a binding of its result carries no obligation. raylib's `default_font()` is the case — its `Font` is raylib's static data. On a function whose declared result is not a `@must_release` type (or a wrapper of one) it is an error. It, `@noinline`, `@track_caller` and `@interrupt` are the attributes a top-level `let` takes; any other is an error.
- **Releasing a borrowed resource is `lyra-W025`** — `unload_font(default_font())`, directly or through a binding or an unwrap: it frees what the lender still uses.

### `@noinline`

**On a function, it is never inlined into a caller** — every specialization of a generic one too. It takes no arguments and goes only on a function. The optimizer inlines a function called once wherever it can, which is usually right; this keeps one apart — to read it in a profile or a backtrace, or to keep a caller of many small, cold ones small. It changes no behaviour, only the code.

### `@track_caller`

**On a function, a trap inside it names the place it was called from**, not its own line — a `panic`, and every runtime check in the body too (an index, overflow, a constraint…). It is how the standard library says the mistake was the caller's: `unwrap` and `expect` on `Maybe` and `Result`, `take`, `split`, `replace`, `to_fixed`, `clamp`, a float's `min`/`max`/`clamp`, `Rng.below`/`between`, `random_below`/`random_between`, `std.ffi`'s checks, `std.tui`'s boxes and `HashMap.with_capacity` carry it. It takes no arguments and goes only on a function.

- **A chain names the first call outside it.** A `@track_caller` function calling another passes on the place it was given, so `unwrap`, which calls `expect`, names the call of `unwrap`. A function without the mark stops the chain: a trap reached through it names the call inside it.
- **Every specialization of a generic one**, an `impl` block's member and a receiver overload alike (the float `min`s). A trait impl's method (`show = (self) => …`) takes no attribute, so has no way to carry it.
- **Made a value, it names where it was made one** (`apply(check, n)`, `let f = check`): the call through the value has no place to give.
- **Refused:** on a non-function, on a `gen` function (its body runs as the sequence is read, after the call has returned), beside `@interrupt` (the hardware calls it), and as a C callback (`lyra-E066`: C passes no place).
- It costs a call one pointer, to a constant record of the place, read only on the way to a trap; nothing once the callee is inlined. The output is the trap's one line, unchanged in form; a console's red screen shows no line either way.

### `@symbol("Name")`

On an `extern`, names the C symbol verbatim (one per declaration); needed because Lyra identifiers are lowercase-leading (`SDL_PollEvent`). Without it the extern's name is the symbol. The backend dedupes `declare`s by symbol: **two declarations of one symbol are one function when they cross alike** (11/02), so `alias Surface = ^u8` or `type Fd = i32` meets the plain spelling, and `i32` meets `u32`, which fill one register the same way. Refused, by the symbol and both locations: another width or count, `...` on one, `u8` beside `i8` (the upper bits differ), a struct by value beside its fields or beside another struct of its shape, and pointers to two types.

### `@link("lib", pkg: "package")`

Names a C library to link, as the linker spells it (`"SDL3"` → `-lSDL3`), on a `module` header (covering every `extern` below) or on one `extern`; unioned across the compile. The optional **`pkg:`** names the pkg-config package that says *where* the library is: `lyrac` asks `pkg-config --libs-only-L` and passes those directories first, so a library outside the linker's default search path (every Homebrew install on macOS) needs no `LIBRARY_PATH`. A package pkg-config does not know — or no pkg-config — costs only the directory, with a one-line note; `LIBRARY_PATH` still applies on top. Ahead of both, `lyrac` searches the install's own **`<root>/lib`** (beside `std/`; `build/lib` for `build/lyrac`), where `build.sh` puts archives a binding's C half is built into (`liblyra-menubar.a`); a shared library there is also found when the program runs (an rpath to that directory), for an install that carries one. `pkg:` is the language's one **named attribute argument**; any other name, a non-string package, or `pkg:` without a library is an error, and a named argument on any other attribute is refused rather than ignored.
