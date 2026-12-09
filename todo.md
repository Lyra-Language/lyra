# Lyra — To-Do

What is **open**. Finished work and its reasoning live in [COMPLETED.md](COMPLETED.md); what
the compiler does today is in `CLAUDE.md`.

Tags: **[OPEN]** not started · **[PARTIAL]** landed in part · **[DECIDED]** settled, not
built · **[IDEA]** not committed to · **[ROADMAP]**/**[DEFERRED]** deliberately later.

**Entries rot: re-run an open entry's own reproduction before acting on it.** Reconciled
against the compiler on **09/22**, which is the date to trust an unedited entry from. That
pass found one entry describing the *opposite* of the behaviour — it claimed a callback
through an array element was charged conservatively when it was not charged at all, which
was a hole in `pure` that the entry's wording had been hiding — three entries describing
work already finished, and one using a word the codebase had renamed. This line is a rule,
not a formality.

## In progress

### Backend — LLVM IR

- **[DONE 11/13] A lambda passing a capture to a `mut` parameter freed the caller's storage**
  — the closure's copy retains nothing, so `replace(s, k)` assigning `s.doc` released the
  enclosing `s.doc.names`. Refused now as `lyra-E024`, as assigning a capture is (COMPLETED.md
  11/13).
- **[DONE 11/11] The M68k backend's multiplies** — an `i32` multiply is `muls.w`/`mulu.w`,
  shifts and adds, or two word multiplies where it can be (patch 0005), and the runtime's
  `__muldi3` takes a checked multiply's sign-extended pair as a signed 32 × 32
  (COMPLETED.md 11/11).
- **[DONE 11/12] A 68000 function past 32 KB crashed llc**: a branch past `bra.w`'s reach is
  now a `jmp` to the absolute address, a `b<cc>` the opposite condition over one (patch
  0006; COMPLETED.md 11/12).

- **[DONE 11/10] A `const` table lent by `ref`**: a negative integer in an element now folds
  to static data, and a table left inlined (an element arithmetic) is lent as a temporary
  rather than failing as "an unbound identifier" (COMPLETED.md 11/10).

- **[DONE 10/30] Reassigning a managed global releases what it replaced**, in `main` too, and
  a borrowed read of one is held for its statement (COMPLETED.md, 10/30).
- **[PARTIAL] Perceus reference counting.** Stages 1–3 (last-use, dup/drop fusion,
  reuse/FBIP on `shared`) are in.
  - Stage 4, reuse specialization (token-conditional dup, static-uniqueness fast path),
    deferred: it saves refcount traffic, not allocations, and carries double-free risk.
  - Hoisting a *conditional* last use; reuse through guards/value-testing payloads; struct
    and tuple reuse.
  - A CFG liveness pass was the candidate for shadowed, reassigned and loop-referenced
    bindings. Measured and settled 09/15 (COMPLETED.md): the loop case is closed by a
    loop-exit release; a reassignment already frees at the store; shadowing stays at scope
    exit, with nothing measured needing more.
- **[PARTIAL] Closure lowering is tiered.** Dev (boxed closures) is in; release = Lambda Set
  Specialization. The monomorphizer it was gated on exists. LSS can only loosen `noalloc`'s
  closure rule, never tighten it.
  - **Measured 09/15, before building anything.** For a small higher-order function
    (`xs.map((x) => x * k)` in a hot loop) clang at `-O2` inlines `map`, makes the closure
    call direct, and deletes the environment box: the optimized IR and timing are identical
    to a hand-written comprehension. The win is confined to a higher-order function too big
    to inline: the prelude's `sorted()` on 2M `i64` keeps its comparator indirect (7 indirect
    calls survive in the optimized merge sort) and runs 0.21 s against 0.165 s for a copy
    with `compare` inlined by hand, the code LSS would emit — about 20%. The other thing LSS
    buys is a language guarantee that a non-escaping capturing closure allocates nothing, so
    `sort_by` with a capturing comparator could be written inside `noalloc` (lyra-E016
    today). Costs: a lambda-set type analysis through the typechecker and one copy of each
    higher-order function per lambda set. Verdict: not worth it for speed alone; revisit if
    the `noalloc` refusal starts biting or a self-hosting profile shows indirect-call cost.

### Traits: a method's own type variables

- **[DECIDED] `Self<…>` through a `where` bound stays refused.** `Result<_, e>` (a hole
  marks the position) and default methods writing `Self<…>` landed 09/15; a bound receiver
  `t` has no head to apply, and giving it one is higher-kinded type variables, which nothing
  asks for.
- **[DONE 11/13] An impl written through an aliased trait import satisfies the bound** —
  the alias is erased to the trait's name in every position (COMPLETED.md, 11/13).

### Modules and tooling

Package management, versioning and separate compilation are out of scope by decision.

- **[DONE 11/13] `lyra-W004` counts a constructor's use for its imported type** — an import
  listing only `Tool` and using `Pen(3)` was called unused, and removing it left `Pen`
  undefined (Termina; COMPLETED.md 11/13).

- **[DONE 10/29] `lyra-W004` counts a turbofish argument as a use** (`layout::<StudioEvent>(…)`;
  COMPLETED.md, 10/29).

- **[PARTIAL] A formatter in Lyra (`lyrafmt`) as the self-hosting probe.** Round trip,
  indentation, whitespace, spacing, inline blocks and **line breaking** (09/19: 90 columns,
  comma lists exploded one element per line) are in; the repo is formatted by it, a
  directory argument is every `.lyra` file beneath it, and both editors format through
  `lyra-lsp`. Breaking covers comma lists, **method chains**, **boolean conditions** and
  **the body after `=>`** (09/21). Left as written: a condition a body follows on the same
  line (`if a || b { … }` — moving the body is a rule about `if`, not about conditions),
  and a `=>` inside a `(`, which belongs to a lambda passed as an argument.
  (Dates and reasoning: COMPLETED.md, 09/15–09/19.) **Worse than left as written**: in
  `if flag(a, "x") { return Skipped("…long…") }` over budget, the comma-list rule claims
  the *call's* arguments and explodes `flag(` one argument per line (seen 09/27, gen.lyra).
  The same happens to `return if c { f(a, b, c) } else { g }` over budget: the call inside
  the `if` is exploded rather than the `if` being broken (seen 09/28, Sheliak's arith.lyra).
  A long **array of short literals** explodes one element per line (17 numbers became 19
  lines, 09/28, Sheliak's beam.lyra); filling rows, as a hand-wrapped array keeps, reads better.
  A **record-update literal** over budget explodes after the base's `|` but keeps the first
  field on the base's line — `Z80Cpu {⏎ new_z80() | pc: 0x1000,⏎ sp: …` (09/28, Sheliak's
  z80scenarios.lyra); the base belongs on a line of its own, or the fields together.
  A **`for` whose one-line body is over budget** is broken at its binders' comma —
  `for i,⏎ inputs in prefs.gamepads { … }` (10/06, Sheliak's prefs.lyra); the body belongs
  on its own lines.
  **It also collapses deliberate spacing** in a table (`7, 7,  7, 7`, grouping rows), which
  is fine, but then a table written as rows of 8 in one line of 24 reads as noise.

- **A block beginning with a name `data` does not parse.** `if c { data.len() } else { 0 }`
  is a syntax error, `data` being taken for a `data` declaration; the same name works
  anywhere else, including later in a block. Found writing `std.rar` (09/29), whose
  parameters are named `data` throughout.


- **[DONE 10/30] A large aggregate passed bare warns `lyra-W031`** (COMPLETED.md, 10/30); `ui`,
  `std` and the examples take `ref` where it fired.
- **[DONE 11/12] `lyra-W031` is gone from Vega, Termina and Sheliak**: Vega's own session took
  its parameters by `ref` (`3021b32`), and Termina's 43 and Sheliak's 4 followed on 11/12.

- **[PARTIAL] The collector in Lyra — the bootstrap proper.** The Go collector is ~7.8k
  lines over a ~5.6k-line AST, so this is sliced rather than attempted.
  - **Slice 1 landed 09/22: the CST accessors a collector needs**, which are not the ones a
    formatter needs. `lyrafmt` walks to leaves by index and never asks what a child *is*;
    a collector asks almost nothing else. `bindings/treesitter` gained `field` (a `Maybe`,
    so C's null node cannot be used as one — hazard 2 made unrepresentable),
    `named_child`/`named_child_count`, `is_missing`, and `text(node, bytes)` taking the
    source's **bytes**, since every offset tree-sitter reports counts bytes while a Lyra
    `string` slices by rune.
  - **Slice 2 landed 09/22: the AST in Lyra (`examples/collector/ast.lyra`) and a printer
    matching `pkg/printer`'s format** (`print.lyra`), for the subset the smallest goldens
    use — `VarDeclStmt` over integer, character, string and lambda literals. Six goldens
    match byte for byte from hand-built trees, there being no collector yet, which pins the
    *format* before slice 3 has to debug a walk at the same time. The AST mirrors the Go
    type and field names, so the **245 goldens are the oracle**. Lyra has no reflection, so
    where Go walks fields generically the printer names them one at a time: alphabetical
    order and the two omission rules are written per node, and a field added to the AST and
    forgotten there shows up as a golden that stops matching.
  - **Its modules are siblings** (`ast`, `printer`, `collect`), as every example's are.
    They were dotted paths for a few hours so a test could import them from a temp
    directory, which resolved only when the module root was the repo root — the editor's
    is `build/`, so Zed showed 11 errors on files the command line called clean.
    `TestRepo_EveryLyraFileChecksUnderBothRoots` is the guard.
  - **Slice 3 landed 09/22: the CST→AST walk** (`collect.lyra`) and `collector.lyra`, which
    prints a file's AST in the goldens' format. **13 of the 238 goldens whose sources can
    be recovered now match from source**, hand-built trees gone. A kind outside the subset
    is skipped rather than guessed, so growth fails by printing too little — visible in a
    diff — rather than by inventing a node. Grow it by making more goldens match; the next
    ones want `\x`/`\u` escapes, lambda parameters and bodies, and the other statement
    kinds.
  - **Slice 4 landed 09/23: the expression tree.** `IdentifierExpr`, `MathBinaryOpExpr`,
    `ExpressionStmt`, and a lambda's real shape — `Parameter` with `IdentifierPattern` and
    `PrimitiveType`, and `ReturnType`. **16 of 238 goldens** match from source, up from 13;
    the count moves slowly because most of the rest want `BlockExpr` and `FunctionCallExpr`,
    but the recursive tree behind them is now in place. Every field holding an expression is
    `shared`, which is the only way a tree is finitely sized — and writing it found two
    compiler bugs and tripped over a third (above).
  - **Slice 5 landed 09/23: calls, blocks and the postfix family.** `FunctionCallExpr`,
    `BlockExpr`, `MemberExpr`, `IndexExpr`, `TupleIndexExpr`. **20 of 238** goldens match,
    up from 16 — and the first two of those five scored *nothing* on their own, which is
    the thing to read correctly: they left **92 goldens blocked by exactly one missing
    node**, and the postfix family cashed four of them in. The next cheap ones are
    `TryExpr`, `RangeExpr` and `NegationExpr`; the expensive ones by count are
    `TypeDeclStmt` (29), `BooleanBinaryOpExpr` (27) and `DestructuringDeclStmt` (24).
  - **The Go collector is now an oracle directly**, not only through its stored goldens
    (`TestCollector_AgreesWithTheGoCollector`): both collectors run on the same source and
    their printed ASTs are compared. The goldens are a curated set, and a slice can add a
    construct none of them exercises *in isolation* — which is exactly what calls and
    blocks were.
  - **Slice 6 landed 09/23: `BooleanBinaryOpExpr`, `NegationExpr`, `TryExpr`, `RangeExpr`.**
    **33 of 238**, up from 20 — the payoff slice 5's measurement predicted, since these are
    small nodes sitting on the tree it built. **85 goldens are still blocked by exactly one
    node**, so the next slice should score similarly. By count the remaining ones are
    `TypeDeclStmt` (29), `DestructuringDeclStmt` (24), `InterpolatedStringExpr` (22), then
    the written-type kinds — `GenericType`, `UnresolvedType`, `ParameterType` (14 each),
    which travel together and are one slice rather than three.
  - **Slice 7 landed 09/24: type declarations.** `TypeDeclStmt` over the three forms
    (`NamedStructType`, `TupleType`, `DataType`) with generic parameters, plus the written
    types they hold — `UnresolvedType` and `GenericType`. **41 of 238**, up from 33. The
    tail of this domain is a sub-domain of its own: `ConstrainedType` blocks 11 of the
    remaining declaration goldens and brings the newtype constraint expressions with it.
    Bigger wins elsewhere: `DestructuringDeclStmt` (24) and `InterpolatedStringExpr` (22).
  - **Slice 8 landed 09/24: destructuring, interpolation and newtypes.**
    `DestructuringDeclStmt` with `DataPattern`, `InterpolatedStringExpr`, `ConstrainedType`.
    **50 of 238**, up from 41. Still uncollected and worth naming rather than discovering:
    a newtype's `where` constraints, and the pattern kinds beyond an identifier and a data
    pattern — **tuple, array and struct patterns**, which is what stops
    `let Some (Ok v) = m` from agreeing with the Go collector.
  - **The harvest, 09/24: 50 goldens to 75, with no new node kind.** Measuring which
    goldens use only *kinds* already built found 78 against a test listing 50 — the other
    28 were blocked by a **field** on a node already collected, which the kind-by-kind
    count cannot see. Optional chaining and const names (separate CST kinds, not flags),
    `pure`/`async` (on the declaration in the juxtaposed spelling, on the lambda in the
    other), a parameter's default, a declaration's generic parameters and its written type
    annotation, the numeric escapes and raw strings. Three needed no code: the golden was
    hand-edited and the whitespace-insensitive comparison in
    `pkg/analyzer/collector/tests` had been absorbing it — it compares bytes now.
    Two more came from the differential test: `bool`'s AST name is `boolean`, and a
    `ReturnType`'s label renders a tuple's elements rather than its `Name` field.
    (COMPLETED.md, 09/24.)
  - **The literal family landed 09/24: 75 goldens to 99**, the best-scoring slice so far
    and the one the harvest's measurement predicted. `FloatLiteralExpr`,
    `StringConcatExpr`, `TupleLiteralExpr`, `ArrayLiteralExpr`, `ArrayRepeatExpr` — five
    small nodes on the tree slices 4 to 6 built, which is the shape that pays.
    A float travels as a **number**: Lyra's formatting is Go's `%v` (both shortest
    round-trip), and the parse is exact in the range every written literal lives in
    (Clinger's fast path). Past it the last digits can differ, and a mantissa beyond an
    i64 used to *trap* — one bad literal took the whole file down rather than collecting
    imprecisely, the compiler's own hazard 3 — so digits past capacity now move into the
    exponent. A literal too large for an `f64` collects as zero, agreeing with the Go
    collector's placeholder on the tree though not yet on the diagnostic.
    (COMPLETED.md, 09/24.)
  - **The second harvest pass, 09/24: 99 to 101, and the field-level gap is closed.**
    Run because the first pass's lesson is that a finished node still hides fields. Two
    goldens used only kinds already built and still differed: a `const` is the same
    declaration under another node kind (`const_declaration`, whose `keyword` field
    carries the word), and a **call** can carry type arguments at its callee
    (`map::<i64, i64>(…)`) — the field `TupleLiteral` already had. **Every golden whose
    kinds are collected and whose source can be recovered now matches**: 104 use only
    supported kinds, 101 match, and the three-golden difference is the orphans below.
    So the next slice is a *kind* slice again, with nothing field-level hiding under it.
  - **Struct instances landed 09/24: 101 to 111** — every stored golden that builds a
    struct. Four shapes behind one node (named fields, the positional shorthand, a record
    update, and the anonymous literal, which is a second *node kind* over the same
    fields), plus `SpreadExpr`, met first as a field's value. Two names worth knowing:
    the field is `GenericArgs` here where a call and a tuple literal spell it
    `GenericArguments`, and the instance's field node prints as `StructField` — the same
    name a *declaration's* field prints under, with different fields. (COMPLETED.md.)
  - **Control flow landed 09/24: 111 to 163**, the largest single move. `IfExpr`, the two
    loops with `MathAssignOpExpr`, `VarReassignmentStmt`, `BreakStmt`/`ContinueStmt`,
    `MatchExpr` with `MatchArm` and `GuardExpr` — and **the pattern kinds**, which are
    most of the score: a destructuring `let` and a match arm take the same node, so
    collecting one collected the other. Literal, wildcard, range, tuple, array, or,
    struct (four shapes of field), rest and binding patterns.
    Two things worth keeping: **`break x` records `x` as a label, not a value** (the
    grammar reads a bare name that way), and a **character pattern prints as a quoted
    rune** where every other literal pattern prints its source text — Go's field is `any`
    and a rune goes in as a type whose `String()` the printer finds. Exact for ASCII;
    a non-printable non-ASCII rune would differ, which the code states. (COMPLETED.md.)
  - **What blocks the rest is now a long flat tail**, which is the shape to expect from
    here: **166 goldens use only supported kinds against 163 matching**, the three being
    the orphans below, and no remaining node blocks more than 3. Sole blockers:
    `LambdaClause` 3, `RegexLiteralExpr` 3, then a run of twos — `AnonymousStructType`,
    `LiteralUnionConstraint`, `IfDestructuringStmt`, `AddressOfExpr`, `ComposeExpr`,
    `SizeofExpr`, `VoidType` — and singles after that. `ArrayCompExpr` with `Generator`
    is the largest pair at 4. A slice from here is a themed handful rather than one node.
  - **Three goldens have no test.** `if_then_expr`, `if_then_expr_multiple_lines` and
    `if_then_expr_with_else_if` are referenced from nothing and record an `if/then/end`
    syntax the grammar no longer has — their contents are the identifiers `else` and `end`
    collected as statements. Delete them with whatever next touches that directory.
  - **Locations landed 09/25, and the slice was mostly its oracle.** The goldens cannot
    check a span — `pkg/printer` skips the embedded `AstBase` it lives in — so the first
    thing built was `PrintASTWithLocations` on the Go side and a `--locations` mode here,
    and then **163 of 163** goldens agree node for node. Every payload struct carries a
    `Location` with a zero default; the collector builds a line table once per file
    (`Source`) and finds a byte offset's line by binary search, since scanning per node is
    quadratic in a file this will eventually be run on.
    Three spans are **not** the node's own and had to be learned from the oracle: an
    interpolation's text run and a raw string both take the whole literal's span, and a
    written *type* carries none at all — a type is compared structurally, so the Go
    collector keeps written types' positions in a side table instead.
    It also found a **missing** location in the Go collector (below), which is the only way
    a missing one ever shows up. (COMPLETED.md, 09/25.)
  - **[PARTIAL] Next on this axis: diagnostics.** The first is in (10/07): `lyra-E088`
    from a CST walk (`refused_arguments`), printed by `--diagnostics` and checked against
    the Go collector's list. The rest need a channel inside the collect walk, which an
    immutable `source` refuses — so it is `mut` threading or a walk per rule.
  - The `SymbolTable` is a second axis, deliberately after the AST: the Go collector builds
    both in one walk, and doing the same here before the AST is checked would mean two
    unverified things at once.

- **[PARTIAL] Hot reload that keeps the program's state — `lyrac run --live` (10/20).**
  Built on macOS ([pkg/backend/LIVE.md](pkg/backend/LIVE.md)), with function values through
  slots and new top-level `let`s initialized on apply (step 4, 10/21); next: Linux through
  `./asan.sh` (step 5), whole static archives in generation 0, then Vega on it.
- **[DECIDED, not built] Qualified type names — `ast.Program` in a type position.**

  **The gap.** A plain `import lib` binds a namespace that works for values and not for
  types: `nums.twice(1)` resolves, `(p: nums.Pt)` is a *syntax* error before it is anything
  else. So a module whose surface is mostly types has no namespace form, and every name has
  to be listed — `examples/collector/collect.lyra` imports **60** names from `ast`. UFCS
  already took the pressure off *functions* (that file's treesitter import is down to
  `{ Node }`); types are what is left.

  This is the alternative to a wildcard import, and the reason to prefer it: a wildcard
  removes information the compiler uses. The import list **breaks UFCS ties** (the decision
  below), and `lyra-W004` now reports a name that only a method call reaches — both go
  silent under `import ast.{ * }`, and a collision arrives from a module nobody read. A
  qualified name adds a spelling and takes nothing away: it binds no bare name, so it
  cannot shadow, cannot collide, and never breaks a tie.

  **Syntax.** `<namespace>.<Name>` wherever a type name may be *written* — parameter,
  return, local annotation, struct field, `type` alias, generic argument, constructor
  payload, `impl` target. The namespace is the one an `import` bound (its last path
  component, or its alias), **not** an arbitrary dotted path: an import is what makes a
  module reachable, and `std.temporal.PlainDate` from a file that imports neither would
  resolve a module nobody asked for.

  **Resolution is the value form's, which already exists.** `visibilityIn(module, name)`
  and `LookupTypeIn` are the `In` forms written for exactly this question, and privacy
  stays structural — a private type in another module is still "not yours", not "unknown".
  `checkWrittenTypeNames` asks "was this name admitted?"; for a qualified reference it asks
  "is that module imported?" instead.

  **The grammar's trap.** `user_defined_type_name` is one token reused for declarations
  *and* references through `alias` — `struct_name`, `data_type_name`, `tuple_type_name`,
  `constrained_type_name` are all it. A qualified form must be admitted only where a type
  is **referenced**; admitting it at a declaration would parse `struct a.B { … }`. It also
  has to sit wherever `include/types/allocation.js` admits a type name, or `shared ast.Expr`
  will not parse.

  **Keep `Name` bare in the AST.** `types.UnresolvedType` carries the name the printer
  prints, and 245 goldens print it; the module belongs beside it (as `TypeRefs` already
  carries a key) rather than inside it. That keeps the golden files, the bootstrap's
  differential test and `pkg/docgen`'s signature round-trip unaffected except where they
  should be.

  **Work, in the order the cross-project rule forces:**
  1. `tree-sitter-lyra`: the new rule, at reference positions only. Pushed **before** the
     dependent `lyra` change, and `parser.c` regenerated with it.
  2. Collector: `parseType`'s new case; `TypeRefs` records the module.
  3. Typechecker: resolve through the named module; `checkWrittenTypeNames` asks the
     import question for a qualified ref.
  4. `pkg/docgen`: signatures are re-rendered in source syntax and round-trip through the
     parser (there is a guard test), so the qualified form has to render.
  5. `lyrafmt`: leaf-driven, so likely free — wants a round-trip case, since a hidden token
     between two leaves is the shape that has bitten it before.
  6. **Both editors' queries**: `tree-sitter-lyra/queries/highlights.scm` and
     `lyra-zed-ext/languages/lyra/highlights.scm` are deliberate siblings with different
     capture names, and a new node kind wants both.
  7. The bootstrap's `collect_type`, which the differential test will demand.

  **Open:** whether a bare `import lib.{ Name }` should then warn when the qualified form
  is used everywhere — probably not; the two spellings are a choice, as they are for values.

- **[DECIDED] A method call does not require the method's name in the import; the list
  breaks ties instead.** Gating was measured against this repo — 44 call sites, 13 files,
  mostly accessors on types with no public fields — and rejected: it taxes what the lack of
  field privacy forces and drags names like `day` into the bare scope. (COMPLETED.md, 09/22.)


### Allocation flavor — `lyra-E018` covers all nine positions (09/24)

Found while writing LANGUAGE.md's new **Allocation flavor** section, by running the same
stack→`shared` crossing through every position that can hold a value. One was silently
wrong, six reached the backend, and all of them report now. Kept as a record of the shape,
since the next position added — a `with` binding, a comprehension clause — will inherit the
same exemption unless it goes through `checkStoredFlavor`.

- **[FIXED 09/24] A `stack`-annotated argument into a `shared` parameter segfaulted,
  silently.** The 09/23 borrowed-argument fix added `checkArgumentAllocation`, which fires
  where `firstAllocationMismatch` *exempts* — one side `Unspecified` — so the common
  spelling was caught and the concrete pair was left to `checkAllocationCompat` on the
  `own` path, which a borrow never takes. Writing the flavor out made the program worse
  than leaving it off. **Fixed:** the call site runs `checkAllocationCompat` for every
  parameter, owning or borrowing, which also closes the structural case (an element's
  flavor inside a borrowed array argument). A test asserting the miscompile was clean
  (`TestAlloc_BorrowedParamFlavorMismatch_Ok`) is what had kept it alive — a borrow reads
  the value *through the parameter's representation*, so "references it in place" was
  never true of a function compiled once. (COMPLETED.md, 09/24.)

- **[FIXED 09/24] Six positions reported nothing and failed in the backend** with
  `aggregate element type mismatch` — rule 5 working and rule 14 not — and two of them
  emitted **invalid IR**, reported by clang rather than by `lyrac`. Annotated init, a data
  constructor payload, a struct literal's field value, an array element, a tuple element,
  a reassignment and an interior write. **All nine positions report now, in both
  spellings** (`checkStoredFlavor`).

  The shape behind it was one sentence, and the fix followed it: a value built by a plain
  construction and bound to a name is `Unspecified`, not `Stack`, so
  `firstAllocationMismatch` — which fires only when both sides are concrete — exempted the
  common spelling everywhere, and `checkArgumentAllocation` covered that exempted pair for
  arguments alone.

  What made it more than one predicate: the rule is about **where the value came from**,
  not what its type is. `let s: shared Node = Node { … }` is legal and `= n` is not, for
  the same `Node` either way, so the check walks the expression — per element for a
  container literal, per branch for an `if`/`match`, and stopping at a construction. The
  case that taught it was `examples/collector`: the collector builds an applied
  constructor as a *named tuple literal*, so that one node means both "an anonymous tuple,
  whose elements are each a storing site" and "a constructor applied, which is built
  here". Reading it only the first way refused the bootstrap's own AST.
  (COMPLETED.md, 09/24.)

### Using a released resource was not reported (09/25)

- **[FIXED 09/25]** `close_it(h)` then `read_it(h)` checked clean, as did reading a node
  out of a deleted tree. `CheckUseAfterMove` counted a move only for a **managed** value,
  on the reading that "a non-managed value is copied, so passing it leaves the original
  intact" — true of every struct except one holding a handle to something Lyra does not
  own. A `@must_release` type is consumed by an `own` parameter now, and its message says
  *released* rather than *moved*, because it is a use-after-free rather than a lost
  uniqueness.
- **[FIXED 09/25] A branch that returns no longer joins.** Required by the above and a
  latent fault on its own: the union at an `if`/`match` counted a release down an arm that
  `return`s as having happened on the path past it, and the loop seed counted one as
  reaching the next iteration. `lyrafmt` is written in exactly that shape twice — release,
  report, return — so the fix above reported it twice before this landed. The union was
  "conservative, matching Rust"; this is the half of Rust's rule it was missing, invisible
  while only managed values could move.
- **[FIXED 09/25] `@must_release`'s second argument is reported, not dropped.** It reads
  one release function by design, and silently ignored the rest — so
  `@must_release(free_it, delete)` read as "either discharges it" and neither the warning
  nor the compiler said otherwise.

### A method-style call showed no signature in hover (09/25)

- **[FIXED 09/25]** `twice(a)` hovered as `twice: (i64) -> i64` and `a.twice()` hovered
  empty. `desugarUFCSCall` synthesizes the callee and nothing recorded a type for it, so
  the TypeTable had a hole and every reader of it answered nothing — the LSP had a fallback
  that rendered the doc comment alone, which is why the symptom was "no signature" rather
  than "no tooltip". Fixed where the hole was: the desugaring records
  `lambdaSignature(fn)`. **The spelling the standard library is documented in was the one
  without a signature in the editor.**

### A name used only method-style is now reported (09/25)

- **[FIXED 09/25] `lyra-W004` gained the case the 09/22 decision created.** A method call
  does not require the method's name in the import list, so `import lib.{ f }` beside
  nothing but `x.f()` lists a name doing no work — `import lib` alone compiles. It said
  nothing, because by the time the check walks the tree a UFCS callee *is* an ordinary
  identifier: `desugarUFCSCall` synthesized it at the method name's position, so a name
  alone cannot tell it from a bare use. The typechecker records the callee's **span**
  (`UFCSCallees`), and the check scans twice — once counting every reference, once
  counting only written ones.
- **The guard is the interesting half.** The list is what breaks a tie between two modules
  exporting the same method name, so dropping the name turns a working call into
  `receiver.f is ambiguous`. A second exporter silences the warning, deliberately coarsely
  — any other exporter, not just one whose receiver would clash — since advice the
  compiler then refuses is worse than advice not given.
- **It also unhid a case that was never reachable**: the module-level UFCS note used to
  exempt the whole import statement, so a genuinely unused member sitting beside a
  method-used one was silent. It exempts the statement now, not its members.
- Fires on about a dozen files across `std`, `bindings` and `examples`, each a real
  redundant name — `std/io.lyra`'s `import std.path.{ parent }` beside only
  `path.parent()`, verified to compile as `import std.path`. **Open:** whether to act on
  them, which is a repo-wide edit and a judgement call about how the library reads.

### `module a.b` carried no location (09/25)

- **[FIXED 09/25]** `CollectModuleDeclaration` built its node without an `AstBase`, so the
  declaration's span was zero — the third node found this way in two days, after
  `ForLoopExpr` and the AST-locations slice. Hazard 14's cost applies (a location-less
  diagnostic escapes per-file filtering), and so does a second one this time: the editor's
  new "add an import after the module declaration" put the line *above* it, because a zero
  span sorts before every real one. **A missing location is invisible until something asks
  where the node is.**

### The C-style `for` loop carried no location (09/25)

- **[FIXED 09/25]** `CollectForLoopExpr` built its `ast.ForLoopExpr` with no `ExprBase`, so
  the node's span was zero. The same gap `for/in` had until 08/18 and the same cost: a
  diagnostic against a zero Location prints no `line:col` and escapes the driver's per-file
  filtering (hazard 14), so a warning on a prelude loop lands on every file compiled.
  **Found by the bootstrap** — the Lyra collector set a span, the two printed ASTs
  disagreed, and a *missing* location has no other symptom inside one implementation.

### A `[]shared T` and a `[]T` in one function segfaulted (09/24)

- **[FIXED 09/24]** Both arrays were built and printed correctly; the crash was at scope
  exit. **The drop glue was keyed on the type's rendering**, and `DynamicArray<Node>` is
  what both `[]shared Node` and `[]Node` render as — allocation flavor is deliberately not
  part of a type's identity, which is right for assignability and wrong for a cache whose
  entries are generated functions. One glue was emitted and both releases called it, so the
  plain array's release ran the boxed loop and read an inline `%Node` as a box pointer.
  **Fixed:** `dynArrayDropFn` keys on `dropKey`, which renders an element's flavor
  (`elementDropKey`). The third instance of one mistake in that key — two modules' private
  `Inner`s, every anonymous tuple in a program, now two element flavors — and they share a
  shape: **a key that renders less than the glue reads.** (COMPLETED.md, 09/24.)

### Recursive types — two bugs the bootstrap's AST walked into (09/22)

An expression tree is the first program here that needs a type containing itself, and
neither way of writing an **optional child** works. `shared` on a plain field is fine
(`struct BinOp { left: shared Expr }` builds and runs); the hole is `Maybe` over one.

- **[FIXED 09/23] A cycle through a generic type's argument was not caught by `lyra-E014`,
  and crashed the compiler.** `struct Lambda { body: Maybe<Expr> }` where `Expr` holds a
  `Lambda` is accepted at declaration and stack-overflows as soon as a value is built:
  `ownership.ownsManaged` → `eachComponent` → `resolveNamedType`, forever. E014 catches
  every direct shape (struct→struct, data→struct→data), and `ownership.go`'s own comment
  states the invariant it is relying on — "a recursive type's cycle must pass through a
  `shared` field (lyra-E014), which is managed, so the recursion returns". The cycle
  through `Maybe<…>` slips past, so the pass runs on a type it assumes cannot exist. A
  cycle through `[]Expr` is *correctly* accepted: an array is boxed, so the type is
  finitely sized. **Fixed:** `collectByValueNames` walks a parameterized type's arguments
  (its closing comment had listed the kind among those "bounded by construction"), and the
  driver skips the ownership passes when the program already has errors — they feed only
  the backend, which never runs on one, and the crash had been swallowing the diagnostic
  that was already in hand. (COMPLETED.md, 09/23.)

  ```lyra
  data Expr = Lit(i64) | Lam(Lambda)
  struct Lambda { body: Maybe<Expr> }
  let main = () -> u8 => {
    let e = Lam(Lambda { body: Some(Lit(1)) })
    0
  }
  ```

- **[FIXED 09/23] A `shared` value passed to a plain parameter was not checked, and the
  callee misread it.** `describe(b.left)` where `left: shared Expr` and `describe` takes
  `(e: Expr)` compiles, then traps at runtime (`match not exhaustive`): the callee reads
  the pointer as an inline value. `lyra-E018` covers this crossing at annotated init,
  reassignment, interior writes, **`own` arguments** and non-borrow returns — a *borrowed*
  argument is the gap, and it is the common spelling. Silent wrong behaviour rather than a
  loud error, so it is the worse kind. Pre-existing (reproduced with a plain `shared`
  struct field, no `Maybe` involved), found 09/23 beside the two below.

- **[FIXED 09/23] `Maybe<shared T>` did not lower.** `aggregate element type mismatch: cannot
  store %Expr into { i64, i64, %Expr }*`, as a struct field and as a data payload alike.
  The backend refusing loudly is rule 5 working, but it leaves an optional child with **no
  spelling at all**: `Maybe<Expr>` crashes the front end and `Maybe<shared Expr>` stops at
  the backend, while `[]Expr` and `[]shared Expr` both build and run. Blocks the
  bootstrap's slice 4, whose `Lambda` needs an optional body and return type. **Fixed:**
  `stampPayloadAllocation` — a context's *allocation* now reaches a construction's payload
  even where its *type* is settled, which the type-directed push declines by design.

## Language surface

- **[OPEN] A comment between two `data` variants is a syntax error**, which lyrac and lyrafmt
  both place at 1:1 (`| A { … }`, a `//` line, `| B { … }`); one before the first variant
  parses. Accept it in the grammar (std/svg, 11/25), and point a parse error at its node.

- **[OPEN] A named tuple is not taken apart by its name**: `let P(a, b) = p` is "cannot
  destructure P(f64, f64) with a data pattern", and a `P(x, y)` arm "expected tuple pattern".
  `let (a, b) = p` and `p.0` work (std/svg, 11/25). Accept the name, and say so in LANGUAGE.md.

- **[DONE 11/13] A Genesis ROM names a trap's file from its root** (`std/genesis/sprites.lyra`,
  not the builder's path): the hero's 185 places lost 7.2 KB (COMPLETED.md, 11/13).

- **[DONE 11/11] A `const` may be another module's `const`** through its namespace: `const
  WIDTH = assets.SCREEN_WIDTH` (COMPLETED.md, 11/11). Vega's starter game can name it once now.

- **[DONE 11/11] A method on an operand that failed charges nothing**, so a type error leaves no
  `lyra-E007` cascade behind it (COMPLETED.md, 11/11).

- **[DONE 10/19] `if let … { } else if … { }` parses**, `else if let` too, and an `if`'s
  `else` may be an `if let`. (COMPLETED.md, 10/19.)
- **[DONE 10/19] A constructor means the type its module reaches** — `TrueColor` in a
  module importing only `project.{ … }` meant another module's `ImportEvent`, the
  alphabetically first; candidates are now ranked by how the module reaches them.
  (COMPLETED.md, 10/19.)
- **[DONE 10/29] A constructor, a literal, a pattern and a type through a namespace** —
  `shapes.Circle(2)`, `shapes.Pt { … }`, `shapes.Dot =>`, `p: shapes.Pt` (COMPLETED.md, 10/29).
- **[DONE 10/30] An inline-record variant is built and matched** — `Square { side: 3 }`,
  `Square { side } =>` (COMPLETED.md, 10/30).
- **[DONE 10/30] An all-caps type or constructor through a namespace** — `lib.RGB`, `lib.A(1)`,
  `lib.LOUD =>` (COMPLETED.md, 10/30).
- **[DONE 10/19] A constructor is a function value** (`on_change: Width`), and **a lambda
  in a generic struct field is typed by it**. (COMPLETED.md, 10/19.)
- **[DONE 11/13] lui writes `on_change={Width}` through** as the name written, not a typed
  lambda calling it (COMPLETED.md, 11/13).
- **[DONE 11/13] lui's wrapper round a style-less component stays**: a component is a
  cascade boundary whatever its sheet, so its one element in its place would be styled
  differently (COMPLETED.md 11/13).
- **[DONE 10/29] `struct X {}`** — a struct with no fields, taking no space (COMPLETED.md,
  10/29).

- **[DONE 09/23] A match arm names alternatives with `|`** (`1 | 2`, `"get" | "post"`),
  over literals and ranges. A binding alternative stays refused, deliberately — see
  LANGUAGE.md § patterns. (COMPLETED.md, 09/23.)
- **[DONE 10/19] An `if` or a `match` is an operand**, on either side of arithmetic,
  `++`, a comparison and `&&`/`||`; and an arm's literal must fit the operation's width.
  (COMPLETED.md, 10/19.)
- **[DONE 09/29] `?.`/`?[` are safe navigation**, desugared by the collector (`lyra-E083` on
  a non-Maybe); and **nullary constructors are or-pattern alternatives**. (COMPLETED.md, 09/29.)
- **[DONE 11/03] Or-pattern alternatives that test a payload** (`Some(_) | None`), and
  alternations at any depth (`Some(1 | 2)`, `(1 | 2, _)`). An alternative that binds stays
  refused, now by name (`lyra-E090`). (COMPLETED.md, 11/03.)
- **[OPEN] Or-pattern alternatives that bind** (`Some(x) | Other(x)`), under Rust's rule that
  each binds the same names at the same types. Nothing has asked for it.
- **[DONE 10/08] `loop { … }` and `while cond { … }`**; `for` only iterates, and the
  C-style `for init; cond; post` is gone. (COMPLETED.md, 10/08.)
- **[DONE 10/08] `while let p = v { … }`**, erased by the collector into `loop { if let … }`.
  (COMPLETED.md, 10/08.) Sheliak's three poll loops and lyra-md's link scan use it.
- **[DONE 10/29] A struct pattern as a `for` binding** — `for { x, y } in points`, in either
  slot (COMPLETED.md, 10/29).
- **[DONE 10/29] A written loop-variable type in the other positions** — a comprehension
  clause and the two-name form's element (COMPLETED.md, 10/29).
- **[DONE 10/29] A private method's hint says it is private**, not "import it".
  (COMPLETED.md, 10/29.)
- **[DONE 11/03] `Type.function()` associated functions**: a member of `impl Type` with no
  `self`, and a trait function through the type it is implemented for. (COMPLETED.md, 11/03.)
- **[DONE 11/13] `Self` in an `impl Type` block is the block's type**, in types, struct
  literals, constructors and `Self.f()` calls (COMPLETED.md 11/13).
- **[DONE 11/03] std's collections, dates and randomness construct through their types**:
  `HashMap.new()`, `Set.new()`, `Rng.seeded(n)`, `PlainDate.new(…)`, `Duration.days(n)`.
  (COMPLETED.md, 11/03.)
- **[DONE 11/13] `Empty - 1` on a `data` type with a `Sub` impl** is still `Empty(-1)`, as
  the entry said to keep it; spaced so, it is one error pointing at `(Empty) - 1`, and
  `Some - 1` (which compiles) is `lyra-W033` (COMPLETED.md 11/13).
- **[IDEA] Admit compound juxtaposed operands** (`Ok f(y)`). Blocked by the
  parameter-position race with destructured lambda parameters; not worth a fragile parse.
  Verify against the corpus, not tree-sitter's "unnecessary conflict" warnings.
- **[IDEA] A `Regex` value type**, literal-constructed and compile-time-compiled like the
  existing DFA positions (`lyra-E052` today). Runtime-built patterns would be a separate
  feature.
- **[IDEA] Regex captures in a pattern** (`r"^(?<n>[0-9.]+)(?<unit>px|%)$" => n, unit`): a
  pattern binds only the whole string today, as the DFA answers only whether it matched. A tagged
  DFA (Laurikari's, as RE2 and re2c do it) records group boundaries without backtracking or
  allocation; std/svg's lengths wanted one (11/24).
- **[IDEA] Producing a raw pointer from an integer** — a separate feature with its own
  safety story.
- **[IDEA] Arenas (`with`)**, refused as `lyra-E050`. If built, the `noalloc` discharge
  needs escape analysis, and a named arena handle mutated from `pure` code needs its own
  purity test.

## Standard library and bindings

- **[DONE 12/08] `std.ecs`** — entities with generations and sparse-set stores, `join`/`join3`
  over `gen` (no allocation; a store written while a join walks it); `ecs_test.go`. The boids
  example exercises it (`examples/boids`): flapping birds hunted by predators, a draw per
  wingbeat pose through `bindings.gpu3d`'s instancing, and a plain-array twin (`plain.lyra`) to
  measure the stores' cost (`boids_test.go`).
- **[DONE 12/08] Boids at scale** — neighbours from a uniform grid; `--boids N` in a world as
  dense. At 10,000 the stores take 9.2 ms a step, the arrays 7.2 (every pair: 78); COMPLETED.md.
- **[DONE 12/08] `bindings.gpu3d` draws instances** — a draw's last two ints name its range of
  the frame's instances (a matrix and a tint each), drawn in one call; `gpu3d_instances_test.go`.
  Also on Vulkan (12/08, the Ubuntu VM's llvmpipe): the test, the viewer and 10,000 boids.
- **[OPEN] `EXT_mesh_gpu_instancing` as one instanced draw** — `draw_model` still sends a draw per
  instance (`node.placed`); a mirrored instance would need a draw of its own (winding is per draw).
- **[DONE 12/08] ECS mistakes caught** — `insert` removes a value a despawned entity left in
  its slot, `prune` drops every dead entity's, joins trap on a removal under them, and
  `despawn_later`/`despawn_marked` defer despawns past a walk; COMPLETED.md.
- **[OPEN] ECS pain points, for language features later** — despawning must remove from every
  store by hand (code over a struct's fields, or `prune` on each); a join per arity (`join`,
  `join3`); no `without(store)` filter yet.
- **[OPEN] ECS joins without any check** — a join still compares each owner, a quarter of the
  boids' cost over arrays; a group keeping stores in step (EnTT's) would join by index alone.
- **[DONE 12/08] `[]T` has `pop` and `truncate`** — the buffer kept, as `clear` keeps it; pop's
  element moved out branchlessly. `std.ecs`'s stores and free list use them, so a removed
  value is released (`llvm_pop_truncate_test.go`, `llvm_ecs_test.go`, leak-checked on Linux).
- **[OPEN] A binary heap in `std.collections`** — Squad's A* and Dijkstra scan their open list for
  the least each step (`squad/src/path.lyra`), fine at 432 hexes, not at a large map.
- **[OPEN] lyra-W004 calls a method-style import unused** — `import path.{ Reach }` is warned
  unused in `squad/src/squad.lyra`, yet removing it refuses `r.reaches(…)` ("import it to call it
  method-style"). The unused-import check must count a type imported for its methods.
- **[IDEA 12/04] HTTP requests** — `std` has no networking. A `std.http` (a curl binding, or
  sockets with TLS) for a game asking an LLM what an NPC says: Vega § RPG world builder, step 6.
- **[DONE 12/04] glTF and OBJ in `std.gltf`/`std.obj`, drawn by `bindings.gpu3d`** — the
  viewer `examples/gpu3d/viewer.lyra` matches the raylib reference's frames on Metal and Vulkan
  (COMPLETED.md 12/04); L toggles its own lights and an HDR environment (image-based
  lighting, 12/06); C looks through the file's cameras (12/06). Open: KTX2 images, shadows from a file's
  lights, a wireframe view, a transmissive surface seen through another
  (each refracts only the opaque draws), and the environment's occlusion only multiplying its
  light (no specular occlusion).
- **[DONE 11/30] TinyVG in `std.tinyvg`** — binary and `.tvgt` read into a value and drawn into
  RGBA by its own rasteriser, matching the site's reference PNGs inside edges; a viewer in
  `examples/ui/tinyvg.lyra` (COMPLETED.md 11/30). Open: the
  GPU through `ui` paths (GUI, below), and lines under a non-uniform `render_at` scale are
  round at the average of the two scales.
- **[IDEA 11/26] A vector graphics editor** — its own MIT app on `ui`, like Termina, opening
  and saving TinyVG and SVG. Its document is TinyVG-shaped plus layers and names; it comes after
  the TinyVG reader and renderer and `ui` paths, and opening SVG resumes `std.svg` (below).
- **[PAUSED 11/26] SVG in `std.svg`**, for TinyVG (above), which covers the uses in sight. The
  parser is the user's own work, so guide and review it before writing any. Then CPU first:
  resvg's tests carry reference PNGs, and the consoles need pixels anyway.
  - **[PARTIAL] Parsing** (`std/svg/parse.lyra`): `<svg>`, `rect`, `circle`, all path data;
    other elements kept by name. Next: styles, transforms, groups, the remaining shapes.
  - **[OPEN] Resolution into a render tree**, as resvg's usvg: absolute commands, `S`/`T`
    reflected, `H`/`V` and arcs as lines and cubics, one matrix per element, inherited paint,
    shapes as paths. Both renderers read only that.
  - **[OPEN] A CPU renderer** — fills, strokes, solid paint — checked against resvg's PNGs
    within a small tolerance, `shapes/` first; gradients, clipping and text later, a test
    directory at a time.
- **[DONE 11/09] A panic in the standard library names its caller** — `@track_caller`, on
  every std function that traps on what its caller passed (COMPLETED.md, 11/09).
- **[IDEA] `@track_caller` on a trait impl's method.** Its members (`show = (self) => …`)
  take no attributes; the mark would need the grammar to admit them there.
- **[DONE 11/09] `parse_args` cannot stop at a command** — `parse_command(args, switches,
  valued)` stops at the first operand or `--`; Termina moved onto it (COMPLETED.md, 11/09).
- **[DONE 11/13] A strict whole-line argument parse** — `parse_strict(args, switches,
  valued)`: flags anywhere among the operands, each declared; Sheliak's `sheliak`,
  `smscheck` and `statetest` use it (COMPLETED.md 11/13).
- **[DONE 11/09] A deflate compressor** — `std.compress.deflate`/`zlib_deflate`, and
  `write_png` filters and deflates its rows (COMPLETED.md, 11/09).
- **[DONE 11/16] An LZ for the 68000** — `std.compress.lz_pack`/`lz_unpack` and
  `std.genesis.pack`, which Vega's Genesis games keep their tiles and maps in; with it
  `@vouched` and `p^` lent in place to a `ref` (COMPLETED.md 11/16).
- **[IDEA] `pack.unpack` a word at a time**: it copies a byte at a time; a literal run or a
  match of 2 bytes or more back could move words (`move.w (a0)+, (a1)+`) where both ends are
  even — measure a scene's start before and after.
- **[DONE 10/19] Markup for `bindings.imgui.ui`** — `.lui` files generated into Lyra by
  `tools/lui`, not a Lyra grammar change (COMPLETED.md, 10/19).
- **[DONE 10/21] `.lui`: components called across files** — `<import src="other.lui"/>`
  reads its components, checks calls and imports the module (COMPLETED.md, 10/21).
- **[DEFERRED] `bindings.imgui.ui`: what the tree lacks.** Keys for repeated labels (ImGui's
  `push_id`), tooltips, tables, child regions, an integer slider, and layout past `Row` and
  `Form`. No caller since Vega and Termina moved to `ui` (11/13): only `examples/imgui` uses it.
- **[DONE 10/27] A float literal array's element times an f32** — unannotated it is refused
  since 10/21 (the array is `[]f64`); with the loop variable written, `for k: f32 in [-1.0,
  1.0]`, the literals now settle at `f32` (COMPLETED.md, 10/27).
- **[DONE 10/27] A tuple index as a comprehension's source** — `[c in g.1 | c]` (COMPLETED.md,
  10/27).
- **[DONE 11/09] `std.io`: walking a directory tree** — `walk_dir(root, keep)`; lyrafmt, lui
  and lyra-md's site moved onto it (COMPLETED.md, 11/09).
- **[DONE 11/13] Termina's `font_files` walks by `walk_dir`**, its depth and its folders
  without a `.` asked by `keep`; it no longer follows a linked folder, which no font
  directory on macOS or Debian has (COMPLETED.md 11/13). Ubuntu's desktop is unchecked.
- **[DONE 11/13] `std.io.exists(path)`**, over `access(path, F_OK)`, and Termina's own
  is gone (COMPLETED.md 11/13). Left: Vega's `game_code.lyra` still calls `dir_names` where
  `read_dir` would do, harmlessly, as it matches names; the file was mid-edit elsewhere.
- **[DONE] Menus installed in the Mac's bar by one function** — `ui` does it for every
  program (`ui/sdl3.lyra` installs `App.menus` through `bindings.menubar`), so Vega and
  Termina no longer walk their own (found 11/13).
- **[DONE 11/11] `bindings.imgui`: the list clipper, payloads, arrays and `IsMousePosValid`**
  — generated: NULL defaults left out, pointer-and-count as `[]T`/`[]string`/`[]u8`, `Maybe`
  handles, `ImVector` lengths, `ListClipper.new()` (COMPLETED.md, 11/11). `set_layout_file`
  had already answered `imgui.ini`.
- **[DEFERRED] `bindings.imgui`: what is still unbound** (no caller since Vega and Termina
  moved to `ui`, 11/13) is listed at the end of `generated.lyra`.
  Left: the `…Scalar` widgets (`ImGuiDataType` and a `void *p_data`: a wrapper per width,
  `drag_i64`, `slider_u8`, would close them), and a callback that must be given (`InputText`'s,
  `PlotLinesCallback`), which `lyra-E066` keeps to a `pub extern` per function. Not wanted:
  `void *` IDs (`push_id_int`/strings do it) and the obsolete functions.
- **[DONE 09/29] `bindings.imgui`: `cancel_quit` and SDL's open/save dialogs**; `std`:
  `string.replace` and `std.json`'s writer. (COMPLETED.md, 09/29.)
- **[DONE 11/15] Defaults in the remaining by-name passes** — captures, `@must_release`,
  the value-range pass, purity and use-after-move's `own` arguments each misread one, a
  dropped trap and a `pure` hole among them; each fixed and probed (COMPLETED.md 11/15).
- **[DONE 11/15] `bindings.imgui` on Linux** — on Ubuntu 26.04 the archive builds, needs
  nothing from libstdc++, and links under `--as-needed` with GNU ld and lld; the examples'
  test passes there (COMPLETED.md 11/15).

- **[PARTIAL] `lyra-md`, a Markdown renderer, and `site`, a directory builder, as the
  standard library's forcing functions.**
  The block level (headings, fenced code, paragraphs, escaping) renders and is pinned by
  `cmd/lyrac/lyra_md_example_test.go`, and **inline spans** (code, emphasis, links,
  images, backslash escapes) landed 09/17 beside it. The block level added `lines`,
  `strip_prefix` and `strip_suffix` to the prelude; **spans added nothing**, and the
  string builder and `replace` this entry predicted were both unnecessary (COMPLETED.md).
  **The site pass landed 09/21** and forced exactly what this entry predicted: `std.path`
  (`join`, `parent`, `base`, `stem`, `extension`, `with_extension`, `normalize`),
  `last_index` in the prelude, `std.io.create_dir_all`, and a `Set` for the link check.
  **Assets landed 09/21** — everything that is not a page is copied where it stands, byte
  for byte through `std.io.copy_file`. **Directory links and the executable bit landed
  09/22**: `../guide/` resolves to that directory's `index.md` and is reported when there
  is none (it was silently *skipped* before, not reported broken as this entry claimed),
  an author's own `index.md` now survives the generated listing, and `copy_file` carries
  the executable bit through `std.io.is_executable`. The rest of the mode still does not
  travel: reading it means `stat`, whose `st_mode` offset differs by platform and
  architecture, so it wants a builtin like `dir_names` rather than a wider guess in
  `std.io`.
  - The ~90× slowdown this entry recorded on 09/17 was **`split` being quadratic**, not
    anything in the renderer; profiled, fixed the same day, and the renderer went from
    1081 ms to 18 ms over 200 KB (COMPLETED.md).
  - **Measuring here has a trap worth writing down**: a freshly built binary's first run
    costs ~270 ms on this machine before `main` starts, which is most of a small
    measurement. Warm the binary and take the best of several runs, or the numbers are
    about the loader. Localizing by reasoning has a worse one — the scanner looked guilty
    and was innocent; `sample` named the real culprit in one run.

- **[PARTIAL] `std.temporal` and `examples/calendar`**, after the web's Temporal API. The
  month grid and then **events** landed 09/18: `PlainDate`, `PlainTime`, `PlainDateTime`,
  `Duration` with ISO parsing, and `today()`/`now_plain_date_time()` through the local
  offset, in a TUI reading an ISO 8601 events file; `PlainTime` and `Duration` arithmetic
  09/19. The **default events file landed 09/22** with `std.env` under it
  (`XDG_CONFIG_HOME`, then `$HOME/.config`), so what is left of that note is editing.
  **Zone rules landed 09/22** (slice one): `TimeZone` over the system's IANA database, with
  the offset, abbreviation and daylight-ness at an instant, checked against Go's `time` at
  ±1s around every transition 1965–2035 in nine zones. **`Instant` and `ZonedDateTime`
  landed 09/22** (slice two), and the **disambiguation** rules and DST-aware arithmetic the
  same day (slice three), checked against Python's `zoneinfo` at every transition of six
  zones. Next: the POSIX footer rule for instants past the table's end (~2037), and then
  the recurring-schedule tool the whole thing was for. **That tool landed 09/22**
  (`examples/schedule/when.lyra`) and the design held: it needed nothing that was not
  already there. **The POSIX footer landed the same day**, so an instant past the table's
  end (~2037) follows the zone's stated rule rather than freezing at the last offset —
  checked against Go at every transition to 2100. `parse_zoned_date_time` and
  `parse_instant` close the round trip 09/22 — what `Show` writes is now readable back.
  What is left for zones: leap seconds, whose records are skipped. **Custom formatting and parsing are deliberately absent**, as they are from
  Temporal, which leaves them to `Intl`: a pattern language wants a program driving it, and
  the one that would is a log analyser.

- **[IDEA] Big-endian byte reads want a home.** The TZif parser has private `read_int` over
  `[]u8`; a second binary format would copy it. `std.bytes` when there is one.
- **[DONE 11/10] A bulk `^T → []T` copy**: `xs.push_from(p, n)`, any C-layout element; eight
  binding loops moved (COMPLETED.md, 11/10). Left: no `CBuffer` method over it, since no caller
  copies bytes out of a `CBuffer`; and nothing writes a `[]T` back into C memory in bulk.
- **[DONE 11/15] `@must_release` on a nominal `type`, and patterns that bind several
  names** — `@must_release(close_fd) type Fd = i32`; each bound name owes what its own type
  carries (COMPLETED.md 11/15).
- **[IDEA] `defer`** as `@must_release`'s companion: the release written beside the acquire.
- **[DONE 11/02] `W022` reads a value chosen from what is held as a view**, as a scrutinee or a
  `let`'s value, where it told the program to release it (COMPLETED.md, 11/02).
- **[PARTIAL] SDL3 bindings, driven by examples, towards an NES-style game.** One example
  per rung, binding only what it uses (`bindings/README.md`). Art is PNG via **SDL3_image**
  (`bindings/sdl3_image.lyra`). The rungs live in `examples/SDL3/nes/`.
  1. `screen.lyra` — 256×240 integer-scaled screen, primitives, debug text. **Done 09/25.**
  2. `sprites.lyra` — PNG sprite sheet via SDL3_image, flips, colour mod, nearest scaling.
     **Done 09/25.**
  3. `input.lyra` — NES pad (D-pad, A, B, Start, Select) from keyboard state and gamepads,
     with pressed-this-frame edges. **Done 09/25**, with the shared `console.lyra`.
  4. `sound.lyra` — APU-style pulse/triangle/noise pushed to an audio stream from the loop.
     **Done 09/25.**
  5. `tilemap.lyra` — scrolling tile background, camera, fixed 60 Hz timestep.
     **Done 09/25.** Keyboard only: gamepad tracking belongs in `pad.lyra` before the game.
  6. `game.lyra` — SLIME TRAIL: one level, patrolling slimes, reach the flag. **Done 09/25.**
  7. `editor.lyra` — a level editor, driving every key constant (generated) and the mouse.
     **Done 09/26.** Still unbound: the GPU API, surfaces, joysticks, text input, the
     clipboard, window management beyond fullscreen, file dialogs.
- **[DONE 11/16] raylib gaps:** uniforms by type and shader mode, `load_materials`,
  `load_texture_cubemap`, `export_image_to_memory`, each read back through a hidden window
  (COMPLETED.md 11/16).
- **[IDEA] The glTF viewer on uniforms:** one lighting program with a `flat` uniform, and
  the 43 parameters as `set_shader_floats` before each `draw_model_mesh`, would drop the
  second program and the parameter texture's bit-packing.
- **[OPEN] glTF viewer gaps:** crossfading node clips; KTX2/Basis textures; framing a model by its morphed rather than its
  rest bounds; a material with more than nine distinct extension textures loses the rest.

## GUI (`ui/`)

The design is the *Lyra GUI — Design* document; `ui/README.md` maps what is built.

- **[OPEN] Paths in the display list** — a path op, filled and stroked, through `ui.tess` and
  both renderers, which replaces the flare's clipped rings and `PaintWave`. Then a TinyVG image
  draws as ops, so Vega shows vector art on the GPU at any zoom (TinyVG plan, above).
- **[DONE 10/30] An interface-wide scale** — `App.interface_scale`: every logical unit that
  many times larger, on top of the display's scale; `Platform.set_interface_scale`, the
  factor in `ui.backend` for the renderers (`TestRun_UiInterfaceScale`). Vega's Settings size
  works again.

- **[DONE 10/21] Phase 1, the seams** — `ui.draw`'s display list, `ui.tess`, the
  `Platform`/`Renderer` traits and `ui.sdl3` over `SDL_RenderGeometry` (COMPLETED.md, 10/21).
- **[DONE 10/21] Phase 2, text and layout** — `ui.text` (HarfBuzz, a FreeType atlas),
  `ui.style` (themes, the five-layer cascade), `ui.layout` (constraints, `paint`); gate
  `examples/ui/settings.lyra` (COMPLETED.md, 10/21).
- **[OPEN] What Vega needs of `ui`** — pictures the program changes, tooltips, modals, the
  smaller controls, dropped files, docking and several windows, then Vega's front end on
  them; designed in `ui/VEGA.md` (10/26), whose §11 is the order. Steps 1–3 (pictures;
  tooltips, modals; the smaller controls, dropped files) done 10/26, 4–6 (docking, several
  windows, lui's elements) 10/27; Vega's front end (§10, step 7) next, its two `.lui` views
  rewritten for `ui` with it.
- **[DONE 11/16] Several windows: what was still the main window's** — AccessKit hears every
  window, `Subscription.InWindow(key, subs)` hears one beside it, and `WindowSpec.title_bar`
  draws its own bar (COMPLETED.md 11/16). Untried: a drawn side window's bar on a Linux desktop,
  as the main window's (below).
- **[DONE 11/16] `TestRun_UiResizeSettles` ran near its budget** — 378 resizes now, not 1,734,
  10 s alone where it took 90; the budget two minutes, set from a measured pass (COMPLETED.md
  11/16).
- **[OPEN] Several windows on Linux are unverified** — X11 placing a torn-off window where
  the tab was let go, SDL's capture carrying the drag past the window, and Wayland, where no
  window is placed and so no tab crosses windows. Play `examples/ui/windows.lyra` in the VM.
- **[DONE 11/16] A docked panel's framework state follows it** — within a window; identities
  stay paths and `Ui` moves a moved panel's state after it (COMPLETED.md 11/16). A panel
  carried to another window still starts afresh there.
- **[DONE 11/16] A modal is heard as one, and keeps the app's shortcuts out** — a modal
  dialog to AccessKit, the window's tree only the dialog while it is open; `App.shortcuts` and
  menus' wait but a menu inside it (COMPLETED.md 11/16). The Mac's own bar still answers.
- **[DONE 10/23] What a terminal needs of `ui`** — an element the program paints, faces and
  fallback, raw input (`ui/TERMINAL.md`, steps 1–8); step 8's second half is the window's
  needs below, Termina now on `ui` alone. Left open from it: the items after this one.
- **[DONE 10/23] What a terminal's window needs of `ui`** — popups, menus (drawn, and native
  on a Mac), a tab bar, the window's controls and a drawn title bar, a file dialog, colour,
  lui's elements; and Termina moved onto them, its releases built from `ui` and the ImGui
  front end gone (`ui/WINDOW.md`, COMPLETED.md 10/23).
- **[OPEN] `ui`: a drawn title bar wants trying on a Linux desktop** — SDL's hit test calling
  `bindings.hittest` for a borderless window (moving it, its edges resizing it) is untested:
  the dummy driver refuses a hit test. And its double click: SDL starts a move at the press, so
  a second click never reaches the program to maximize (`ui/WINDOW.md`'s open question 3).
- **[DONE 11/16] `ui`: a tab's label ends in "…" where it is cut** — `text_overflow:
  TextEllipsis`, CSS's `text-overflow` (lui's too), on any paragraph (COMPLETED.md 11/16).
- **[DONE 11/16] `App.start`**: commands carried out once before the first frame, so
  `[FocusKeyed("term")]` focuses from the start (COMPLETED.md 11/16). Termina still asks it
  from its painter's first `on_size`, and could move to it.
- **[DONE 11/16] A script's key is pressed and released** (`ui.script`), the modifiers let go
  first, so none are held after `Ctrl+r`. Quoted text stays an input method's, with no key
  (COMPLETED.md 11/16).
- **[PARTIAL] What raw input left out** (`ui/TERMINAL.md` §3): the keypad's keys, a `cursor`
  style property and the Terminal role built 11/16 (COMPLETED.md). Left: a key's repeat flag and
  physical code, which SDL's key event in `bindings.sdl3` does not carry and nothing reads yet.
- **[DONE 11/16] `Fonts.cells` measured: no cache needed** — a 200×60 screen costs about 1 ms
  of CPU a frame at `-O2`, and a cache by face order and character made no difference: a
  HarfBuzz lookup costs what a hash map's does (COMPLETED.md 11/16).
- **[DONE 11/16] `ui.text`'s hinting is the platform's unless a program says**: the host asks
  `Platform.unhinted_text` once (none on Apple's systems); `Fonts.set_hinting` keeps a
  program's choice (COMPLETED.md 11/16). Termina's own line choosing it is now redundant.
- **[PARTIAL] `ui.text`: left to right, runs by face only.** Runs are cut by face, not by
  script (Latin and Hebrew in one face are shaped as one run), and there is no bidi; a ZWJ
  sequence is not one glyph across a terminal's cells. Text alignment and the ellipsis are built
  (COMPLETED.md 11/16).
- **[DONE 10/22] `ui.text`: the atlas's pages** — a page a texture, added when a glyph fits
  in none, the least recently drawn emptied past `ATLAS_PAGES` (COMPLETED.md, 10/22).
- **[DONE 11/16] `ui.layout`: an image fades with its opacity** — `DrawOp.Picture` had gained
  an opacity with pictures (10/26), but `paint` still drew an `image` element at 1.0
  (COMPLETED.md 11/16).
- **[DONE 11/16] `./asan.sh` has HarfBuzz, FreeType and a font** (`asan.Dockerfile`), so the
  `ui` tests run there as on CI; a preflight fails an image built without them (COMPLETED.md).
- **[DONE 10/21] Phase 3, interaction** — `Node<e>`, `ui.interact` (identity, hit-testing,
  focus, the keyboard, a drawn text field), `ui.app`'s loop, `ui.script`; gate
  `examples/ui/form.lyra` (COMPLETED.md, 10/21).
- **[DONE 10/21] Phase 4, markup and reload** — lui's `ui` target (tokens, global and themed
  sheets, parts, imports across files), commands and subscriptions, `Node.map`, `Host` for
  `lyrac run --live`; gate `examples/ui/components_view.lui` (COMPLETED.md, 10/21).
- **[DONE 10/21] Phase 5, polish** — a layout cache by identity, frames drawn on demand,
  batched geometry calls, and an accessibility tree to VoiceOver through AccessKit
  (COMPLETED.md, 10/21).
- **[DONE 10/21] Flex and grid** — `flex`, `grid`, layout style properties, `<Flex>`/`<Grid>`
  and CSS's properties in lui; demo `examples/ui/layouts_view.lui` (COMPLETED.md, 10/21).
- **[DONE 10/21] Media queries, selector lists, window limits** — `Rule.media`, `@media` in
  lui, the cache keyed on media answers, `App.min_size`/`max_size`, live resize in the Layouts
  demo (COMPLETED.md, 10/21).
- **[DONE 10/21] The GPU renderer and effects** — `ui.gpu` over SDL_GPU (Metal), shadows,
  gradients, filter and backdrop blur, CSS syntax in lui; demo `examples/ui/effects_view.lui`
  (COMPLETED.md, 10/21).
- **[DONE 10/21] Overflow and scrolling** — `overflow_x`/`overflow_y`, overlay scrollbars,
  wheel/drag/keys, a window that scrolls; demo `examples/ui/overflow_view.lui` (COMPLETED.md, 10/21).
- **[PARTIAL] Scrolling is immediate.** A trackpad scrolls by its points, keeps the system's
  momentum on macOS and rubber-bands past an end (COMPLETED.md 11/16). Left: a wheel's line
  glides rather than jumps (a per-scroller animation in `Ui`).
- **[DONE 11/16] Scrollbars: width, a stable gutter and auto-hiding** — `scrollbar_width`,
  `scrollbar_gutter`, `scrollbar_autohide` (lui's too); the track and thumb still style colour and
  radius only (COMPLETED.md 11/16).
- **[DONE 11/17] A sheet sets the window's overflow** — `App.window_overflow` is a layer
  beneath every sheet on the root (`Cascade.window`), no longer its inline style
  (COMPLETED.md 11/17).
- **[DONE 11/17] The cascade parses a sheet's selectors once**, as it gains the sheet, not per
  element: a fresh layout of the layouts demo is 2.9 times faster, and cached frames are as fast
  as before (COMPLETED.md 11/17). No index by tag: a compiled rule's tag test is one compare.
- **[DONE 10/22] Transitions** — CSS's `transition` in `Style` and lui, `ui.motion`, paint-only
  properties blended after layout, sizes through the next; the effects demo (COMPLETED.md, 10/22).
- **[PARTIAL] Animations beyond transitions**: a change back is shortened, `font-size` and
  `line-height` transition, and `on_transition_end` raises an arrival (COMPLETED.md 11/17).
  Left: `@keyframes`/`animation`, and transforms (there are none yet).
- **[DONE 11/17] A `ui.app` host whose state is an array does not build**: any `[]T` parameter
  written `_` (a view's `(_: s)`) was refused; a pattern naming the whole array now binds it,
  generic ones under their substitution. COMPLETED.md 11/17.
- **[DONE 11/17] Scrollbars and a field's placeholder, caret and selection do not transition**:
  each is moved on under its element's identity, a field's colours made again from its parts;
  a thumb's hover now reaches the layout cache's key. COMPLETED.md 11/17.
- **[DONE 11/17] An idle `ui` window ignores SIGTERM**: `bindings.wake` puts a handler in front
  of SDL's for SIGINT and SIGTERM that also wakes the wait, so SDL's quit arrives. COMPLETED.md 11/17.
- **[OPEN] `ui.gpu` on Windows.** macOS (Metal) and Linux (Vulkan) draw from one GLSL source
  (COMPLETED.md 12/04); D3D12 wants DXIL or DXBC from the same SPIR-V (shadercross's HLSL
  output, then DXC or vkd3d), once Lyra builds for Windows at all.
- **[OPEN] Effects not built**: `text-shadow`, `opacity` as a group (an offscreen layer — today
  it multiplies into each colour), other `filter` functions, conic gradients, a gradient's
  `to corner` by the box's diagonal (taken as 45°), more than eight stops on the GPU
  (resampled).
- **[DONE 11/17] Typechecker: a trait method's signature names types in the caller's scope.**
  Each trait's signatures are now stamped from the trait's own module (`stampTraitSignatures`),
  as a type's fields are. COMPLETED.md 11/17.
- **[OPEN] `ui.gpu` prepares a frame in ~2 ms for 8,760 instances** (400 labelled boxes): 80
  floats an instance, pushed one at a time. A packed instance or a typed buffer would cut it;
  only worth it when a screen's frame misses its refresh.
- **[DONE 10/21] Live resize is the framework's** — `Platform.on_live_resize`, `ui.app`'s
  `follow_resizes` over a `shared` running window, for `run` and for a program's own loop
  (COMPLETED.md, 10/21).
- **[DONE 11/17] `@media` range syntax and more features**: ranges, `aspect-ratio`,
  `resolution`, `prefers-reduced-motion` and `(not (…))`, as `Media.tests` (COMPLETED.md 11/17).
- **[DONE 11/17] `prefers-reduced-motion` was macOS's alone**: GNOME's `enable-animations` is
  read too, and a change on macOS raises `MotionChanged` in an idle window. COMPLETED.md 11/17.
- **[OPEN] Reduced motion: GNOME's change wakes no idle window**, seen when something else
  does (its signal needs a GLib main loop); KDE's and Windows' `SPI_GETCLIENTAREAANIMATION`
  are unread.
- **[DONE 11/18] Grid: named areas, lines from the end, `justify-content`/`align-content`.**
  `grid_areas`/`grid_area`, `GridSpan.end` and negative lines, and the tracks packed, in `ui`
  and lui. COMPLETED.md 11/18.
- **[DONE 11/18] Flex and grid margins**: `Style.margin`, lengths and `auto` on every side,
  in both layouts and lui's `margin`. COMPLETED.md 11/18.
- **[DONE 11/18] Percentages**: `width`, `height` and their `min_`/`max_` are an `Extent`,
  `Px` or `Percent`, in `ui` and lui; lyra's, Vega's and Termina's literals converted.
  COMPLETED.md 11/18.
- **[DONE 11/18] A Row's or Column's child takes a percentage along its line**: a child sized
  by one there is given the line's bounded length (`sized_along`). COMPLETED.md 11/18.
- **[DONE 11/18] Baseline alignment in grids, and `last baseline`**: a grid row's baseline
  groups with their shims, and `AlignLastBaseline` in flex rows and grids. COMPLETED.md 11/18.
- **[DONE 11/18] lui's two-value `padding` is CSS's**, down then across, with the three-value
  form too; the three views using it swapped, their modules unchanged. COMPLETED.md 11/18.
- **[OPEN] Layout: intrinsic widths are measured afresh each time** — a flex item's or grid
  item's min- and max-content, outside the cache. A container unchanged is reused whole, but
  one that changes re-measures every item; memoize by identity if a large grid shows it.
- **[DONE 11/18] `order` no longer reorders Tab's focus**: `Placed.source` keeps the tree's
  place, which Tab and the accessibility tree walk by. COMPLETED.md 11/18.
- **[OPEN] A GPU renderer is not needed yet.** Measured 10/21 (Apple Silicon Mac, SDL's
  Metal renderer, 1200×900): 400 labelled boxes (800 ops) take 7.2 ms to lay out fresh and
  0.31 ms cached, 1.9 ms to paint, 1.6 ms to tessellate and submit (0.6 ms of it
  tessellating); 100 boxes 2.1 / 0.09 / 0.54 / 0.39 ms. Geometry is not the cost; revisit for
  rounded clips (a stencil) or when a screen's draw passes ~4 ms.
- **[OPEN] AccessKit on Linux and Windows.** `bindings/accesskit` builds the macOS adapter
  only; elsewhere the stub, and `ui.sdl3` tells nobody. The same release has the Unix
  (AT-SPI) and Windows (UIA) adapters; the shim needs their window handles and, on Unix,
  root-window bounds.
- **[OPEN] `ui.access`'s actions are unchecked against VoiceOver.** VoiceOver reads the form
  and its highlight fits each control (10/21, once bounds went over in pixels); pressing,
  setting and stepping from VoiceOver are tested headless only.
- **[DONE 10/22] `ui.access`: a slider's value set as text** — read with the prelude's new
  `parse_f64` (COMPLETED.md, 10/22).
- **[DONE 10/30] A private generic struct as another module's type argument lays out**; `ui`'s
  `Cached<e>` and `Opened<e>` are private again (COMPLETED.md, 10/30).
- **[DONE 11/18] A generic struct literal's field takes its context from the function's own
  variable**, as a constructor's payload does: `rigidTypeVarsAt`. `ui.layout`'s
  `layout_cache` writes `HashMap.new()`. COMPLETED.md 11/18.
- **[DONE 10/27] A stated type reaches the value that needs it** in six positions: a field
  assignment, a generic struct literal's fields, a `None` default at two instantiations, a
  lambda constructor payload, an array element beside a typed sibling, and a method's
  receiver when its return settles it. (COMPLETED.md, 10/27.)
- **[DONE 11/18] `ui.app`'s file commands run off the loop**: `Platform.read_file_later` and
  `write_file_later`, answered as `FileRead`/`FileWritten` by tag; `ui.sdl3` through
  `bindings.worker`'s one thread. COMPLETED.md 11/18.
- **[DONE 10/23] lui's `ui` target's menus, tab bar, swatch, window buttons and `Fragment`**
  (`ui/WINDOW.md` step 8, COMPLETED.md 10/23).
- **[DONE 10/27] Backend: a lambda capturing in a generic function** — any capture, by a
  lambda whose signature names the enclosing type variable (`(it: e) -> …`); its calls were
  taken as generic (COMPLETED.md, 10/27). `lay_tab_strip`'s function is right as it stands: a
  capture is the value at creation, so the lambda would have placed every tab at `x = 0`.
- **[DONE 10/29] An untyped lambda parameter with no context is reported once, at the
  parameter**, asking for an annotation. (COMPLETED.md, 10/29.)
- **[DONE 10/29] A string pattern holding an escape** (`"\\"` as a `match` arm) matches
  what its literal builds; lui's `rune_literal` is a `match` again. (COMPLETED.md, 10/29.)
- **[DONE 11/20] lui names an import's module from the program's root**: `<script module="…">`
  names a file's module (and writes its header); an import takes the imported file's, or its
  path resolved from this one's, `..` included. COMPLETED.md 11/20.
- **[DONE 11/01] A body binding over a bounded parameter is not the parameter** — a `pure`
  function could run `let g = noisy; g(1)` (COMPLETED.md, 11/01). Passing a captured `pure`
  parameter on had worked since 10/27; this entry had gone unclosed.
- **[DONE 10/27] Grammar: `if let` as an arm's expression** — the collector erases it to the
  braced form, as a bare `break` (COMPLETED.md, 10/27).
- **[DONE 10/22] `ui`: states as pseudo-classes** — `:hover`, `:active`, `:focus`,
  `:focus-visible`, `:focus-within`, `:checked`, `:disabled`, `:enabled`, class-level
  specificity; the class form dropped (COMPLETED.md, 10/22).
- **[PARTIAL 10/30] A generic struct's default with children is typed per instantiation** —
  copied per literal where it binds nothing (`[None]`, `(None, 0)`, a struct literal). **A
  lambda default is still one node**, typed by its first instantiation; a literal at another is
  refused by name. Typing it per instantiation needs it lifted into a generic function the
  monomorphizer specializes (COMPLETED.md, 10/30).
- **[DONE 11/20] A lambda takes its context from a type naming the enclosing declaration's
  variable**: a binding's, a return's, a field's and a call's return context, through
  `rigidTypeVarsAt` (`elaborateLambdaInScope`). COMPLETED.md 11/20.
- **[DONE 10/22] `ui`: a select** (HTML's `<select>`, `select`/`SelectSpec`, lui's
  `<Select>`) — its list floats over the page (`Laid.floats`) (COMPLETED.md, 10/22).
- **[DONE 10/23] `ui`: a select's list scrolls and flips** — placed as a popup's content is
  (`ui/WINDOW.md` step 1, COMPLETED.md 10/23).
- **[DONE 11/20] `ui`: a swatch is heard as a colour well**: `ColorWellRole`/`AxColorWell`, its
  patch's colour AccessKit's colour value. Not yet heard through VoiceOver itself. COMPLETED.md
  11/20.
- **[DONE 11/20] `ui`: AccessKit is told a select is expanded, and what a popup or a menu is** —
  expanded and has-popup on selects and openers, menu roles, a popup's dialog, a tab's
  `selected` (COMPLETED.md 11/20); checked as the tree `ui.access` builds, not yet in VoiceOver.
- **[DONE 11/20] `ui`: a disabled control is told to assistive technology**, and a disabled
  element disables the controls inside it, as CSS's disabled `fieldset` (COMPLETED.md 11/20).
- **[DONE 11/23] `ui.interact`: a caret moves by grapheme cluster**, through `std.unicode`
  (UAX #29, Unicode 17), Backspace and Delete with it (COMPLETED.md 11/23).
- **[DONE 11/23] Termina's command line moves by grapheme cluster**, through `std.unicode`
  (termina 60da2cb).
- **[DONE 11/23] `ui.interact`: a field's caret blinks**, and typing is undone a word at a
  time (COMPLETED.md 11/23).
- **[DONE 11/01] `Node<void>` compiles**: a void value is the empty struct everywhere but a
  function's result, so one can be bound, passed and held in an array. `NoEvent` is gone
  (COMPLETED.md, 11/01).
- **[DONE 11/02] lyrafmt is idempotent on a broken `=>`**: a planned break now indents as a
  written one does, and a `=>` sharing its line with its brace explodes the brace instead
  (COMPLETED.md, 11/02).
- **[DONE 11/11] lyrafmt breaks a long line ending in a comma**, and breaks an inline block or
  struct literal before a list beside or inside it, never an arm's pattern (COMPLETED.md, 11/11).
- **[DONE 11/11] lyrafmt indents a comment before a list's closer with the list**, and a
  struct's newline-separated fields each at the field level (COMPLETED.md, 11/11).
- **[DONE 11/23] `ui.sdl3`'s platform half is tested**: SDL's events pushed onto its queue
  (`bindings.sdl3`'s `push_event`) and read back through `next_events` (COMPLETED.md 11/23).
- **[DONE 11/23] A rounded clip is rounded on SDL's renderer**: what it holds is cut to its
  corners as it is drawn (`ui.tess`'s `clip_rounded`; COMPLETED.md 11/23).
- **[DONE 11/24] `KeyDown as SdlKeyDown` stands beside another module's `KeyDown`**: each
  erased use records the module the alias named, as a namespace's does (COMPLETED.md 11/24).
- **[OPEN] An install carries `ui/`** beside `std/` and `bindings/` once a shipped program
  uses it — Vega's release copies those two into its lyra.
- **[OPEN] Vega: `bindings.sdl3.Event` grew `TextInput`, `WindowResized`,
  `WindowScaleChanged`, `WindowMoved` and `WindowCloseRequested`.** A `match` over it with no
  wildcard arm (none in this repo) is no longer exhaustive.

## Array comprehensions

- **[DONE 11/03] A comprehension clause whose source uses an earlier one** (`[row in grid,
  cell in row | cell]`): lowered inside the loop it depends on, the box growing. Guards and
  later sources stopped taking a local's only reference on the first iteration. (COMPLETED.md,
  11/03.)
- **[DONE 11/03] A way out of a comprehension releases its box** and what it holds so far: a
  `?`, `return`, `break` or `continue` in a result, guard or source. (COMPLETED.md, 11/03.)
- **[DONE 11/03] A way out releases the operands already evaluated beside it**: an aggregate's
  or call's owned operands, and a dynamic array's box, for a `?`, `return`, `break` or
  `continue`. (COMPLETED.md, 11/03.)
- **[DONE 11/03] An inlined sequence function's `own` argument beside a way out** is held until
  `bindInlineParams` frames the parameters. (COMPLETED.md, 11/03.)
- **[DONE 11/03] An assignment's target is walked for what it evaluates**: every index on the
  path, so a temporary there is released and an `own` argument there retained. An operand can no
  longer move the binding being written. (COMPLETED.md, 11/03.)
- **[DONE 11/03] `lyra-E019` counts an assignment's store as a use**, after its operands:
  `ys[swallow(ys)] = 7` and `ys[0] = swallow(ys)` are refused. (COMPLETED.md, 11/03.)
- **[DONE 11/03] An assignment finds its place after its operands**, so one that reassigns the
  array or grows it out of its buffer no longer has the store land in freed memory. A bounds trap
  comes after the value now. (COMPLETED.md, 11/03.)
- **[DONE 11/03] A by-reference argument can't dangle by way of a global**: its place is found after
  every argument, and lending out a mutable global's array or `shared` value is `lyra-E091`.
  (COMPLETED.md, 11/03.)
- **[DONE 11/11] A by-reference argument can't dangle through a second name in its call**: storage in
  a box lent beside a `mut` that can hold that box is `lyra-E097` (COMPLETED.md, 11/11).
- **[DONE 11/12] A local sharing a global's box, grown by the callee through the global**:
  `var zs = g; via(zs[0])` is `lyra-E098` when the call may write a global able to hold the box
  (COMPLETED.md 11/12).
- **[DONE 11/12] A function value E098 can't see**: a call through one may run any function that
  escaped as a value with as many parameters (COMPLETED.md 11/12).
- **[DONE 11/03] A box's storage can't be lent to a function returning a sequence** (`lyra-E092`),
  which answers a later argument freeing it and the consumer freeing it both. A sequence held as a
  value can't take a by-reference parameter, which crashed `lyrac`. (COMPLETED.md, 11/03.)
- **[DONE 11/03] `for x in ys { ys = [...] }` holds what it walks**, and so does a comprehension, a
  string and a `gen` over the array, where the body can replace it; the loop variable too, where it
  can write an element. A consumer's `continue` no longer frees what its producer holds. (COMPLETED.md, 11/03.)
- **[DONE 11/03] A walk ends where the array now does**, so `ys.clear()` by any name, call or `gen`
  consumer leaves nothing released to read: the length is asked afresh each iteration. (COMPLETED.md, 11/03.)
- **[DONE 11/11] A loop variable is held when a second name can release it**: a write through the
  walked type, a call handed something holding it, and any call over a global's or box's walk
  (COMPLETED.md, 11/11). Left: a parameter walked while a callee writes the global it came from.
- **[DONE 11/11] A bare argument beside a `mut` is held for the call**, so `f(ys, ys)` reads the
  array it was given (COMPLETED.md, 11/11).
- **[DONE 11/11] A global reached through a namespace is a place**: `lib.queue[0] = 1`, a field,
  a whole reassignment, `+=`, a `mut` argument and `&mut` write the module's own (COMPLETED.md, 11/11).
- **[DONE 12/04] A `Seq` beside another clause** (`[n in ns, i in upto(n) | i]`) is lowered at its
  depth and the comprehension grows; a value walked past its end no longer resumes a done coroutine. (COMPLETED.md, 12/04.)
- **[DONE 09/29] A field, an element or a parenthesized expression is a comprehension
  source.** (COMPLETED.md, 09/29.)
- **[DONE 10/19] A constant is a comprehension source** — `[p in PAIRS | p.1]` was a
  syntax error at `in`: an all-caps name lexes as a `const_identifier`, which the clause's
  source list lacked. (COMPLETED.md, 10/19.)
- **[DONE 10/29] A field, an element or a tuple position as a guard** (`[p in pairs | p.0 |
  p.1]`; COMPLETED.md, 10/29).
- **[DONE 10/19] A later `let … else` no longer hides an earlier binding of its name**, a
  plain destructuring neither, and a destructured name is rebound like a `let`'s.
  (COMPLETED.md, 10/19.)
- **[DONE 10/19] `if` is an operand** — see Language surface. (COMPLETED.md, 10/19.)
- **[DONE 10/19] A field refuses the wrong array** — `h.items = [true]` (or a
  comprehension of `bool`s) into a `[]Item` field passed `lyrac check` and failed in the
  backend; the check now runs before the field's type is pushed into the value.
  (COMPLETED.md, 10/19.)

## Lazy sequences — `gen` and `Seq<t>`

- **[OPEN] Shapes still refused:** a plain function returning a sequence from a block body;
  a lambda literal inside a `gen` used as a value; a `mut` parameter on one; `yield from`
  over an array, string or range.

## Ranges

- **[IDEA] Open-ended expression ranges (`0..`)**, now possible over `Seq`. Patterns and
  constraints already allow open bounds; the expression form deliberately does not yet.

- **[DONE 09/23] A range pattern is written in its scrutinee's units.** `'0'..<='9'` on a
  rune; numeric bounds there are refused. (COMPLETED.md, 09/23.)

## Pit of Success

- **[OPEN] An import of a name its module does not have is no error**: `import std.xml.{ nope }`
  unused passes `check` (W004, "never used"), and used is "undefined function" at each use, its
  consequences cascading (26 errors for two names, 11/25). Refuse it at the import, naming the
  module, and let the uses stay quiet — an unknown module's names cascade the same way.

- **[OPEN] A value computed and dropped is silent** unless it is a call (`lyra-W006`): the tail
  of an `if` with no `else`, a `match` or constructor as a statement (`if let Some n = p(s) {
  Some(n) }` then `None`, std/svg's first parsers, 11/24) — always `None`, reading as an early
  return. Warn where a non-void value reaches a statement that discards it, naming `return`.
- **[OPEN] A `while let` (or `if let`) whose pattern cannot fail is silent**: `while let (x, y, end)
  = pair_at(b, i)? { … }` never ends by its pattern, only by the `?` returning an `Err` — std/svg's
  pair loop, 11/25, failing every multi-command path. Warn as E077's check does, naming `loop`/`let`.

- **[IDEA] Overflow policy on a `newtype`** (`where wrapping` / `saturating`), so a hash
  accumulator need not spell `wrapping_*` per op and `saturating` can clamp to a `range`.
  Open: explicit-method precedence, and whether saturation clamps every intermediate or
  only at store. Wrapping-only is the cheap first slice.
- **[DONE 11/09] Narrowing has named methods** (`truncate`/`saturate`/`narrow`), taking the
  target from a turbofish or the context. (COMPLETED.md, 11/09.)
- **[PARTIAL 10/29] An uppercase type parameter** (`let f<R> where R: Renderer`): the parse
  error now says a type parameter is lowercase and gives the list fixed (`<R>` is `<r>`).
  **[OPEN]** the errors the parser's recovery leaves after it — "unknown type \"R\"",
  "unknown type \"Renderer\"" — still follow it.
- **[DONE 11/11] A value copied before a call that changes it warns `lyra-W032`**, in a call, tuple,
  array, constructor or struct literal (COMPLETED.md, 11/11). **[OPEN]** Vega's 14 `(s, ask(s, …))`
  sites warn: `ask` writes `s.prompt`, which those copies drop and nothing reads.
- **[DONE 11/11] `==` on a type holding a function value is refused where it is written**, naming
  the path to the function (COMPLETED.md, 11/11).

## Functional / imperative blend

Item numbers (#3–#8) are cited from code comments.

- **[PARTIAL] Only parameters and bindings are effect-polymorphic.** A callback reached
  through a **struct field** is charged `AllEffects` — conservative, so a *pure* callback
  in a field is refused too, which is the remaining gap. Reaching one through an array
  element, another call's result, or a lambda literal in call position was charged
  **nothing** until 09/22, which was a hole in `pure` rather than conservatism: the effect
  ran. Now charged (a literal by its own body, the rest `AllEffects`). This entry used to
  claim all three were already `AllEffects`, which is how the hole survived being read.
  (COMPLETED.md, 09/22.)
- **[OPEN] A `let` binding's declared bound is lost.** `let f: pure (i64) -> string = …`
  reads back as `(i64) -> string`, so `Some(f)` is refused where `Maybe<pure (i64) -> string>`
  is declared; a parameter keeps its bound (10/27).
- **[OPEN] A declared callback bound is not inferred.** Forwarding an unconstrained
  parameter into a bounded slot is rejected instead of propagating the bound outward.
- **[IDEA] A suppression syntax** (`#[allow]`-like). Becomes a gap once a second
  opinionated lint lands.
- **[IDEA] `det`/`noalloc` missing-bound warnings behind an opt-in flag**; measured too
  noisy to default on.
- **[OPEN] (#3) Purity inference phase 2 for trait-method clauses.** Method clauses re-walk
  the AST because `CollectLambdaClause` records no scope.
- **[PARTIAL] Impurity of an imported function.** Scoped and mostly answered 09/22: the
  answer is **both** — inference across the merged program for free functions, and a
  declared bound at the boundary for trait methods, which a bound call now believes instead
  of joining over every impl. (COMPLETED.md, 09/22.)
- **[OPEN] A `pure` function changes a `ref` parameter's arrays through a call's result.**
  `lyra-E007` refuses `var ys = b.xs; ys[0] = 9`, but not `var r = b.row(0); r[0] = 7`
  (a method returning `self.rows[k]`) nor `var t = [k in … | b.row(k)]; t[0][0] = 9`: the
  sharing is followed through places, not through what a call returns. Vega's scene editor
  painted the project's palettes this way (11/23); a call returning a managed value from a
  `ref` argument should count as sharing its storage.
- **[DONE 09/23] W018 on a trait method advises the trait.** An impl's own bound says
  nothing about its siblings, so only the trait's is what a `where t: Trait` call can rely
  on — and an impl inherits it, so the trait is the one action that covers every impl.
  (COMPLETED.md, 09/23.)
- **[DONE 11/03] (#4) `ref`/`mut`/`own` outside parameter position** is refused: a return, a
  local, a field or an element (`lyra-E093`), and a function value's parameter (`lyra-E094`).
  `-> ref` was a use after free, and an `own` function as a value now is `lyra-E082` too
  (COMPLETED.md, 11/03).
- **[OPEN] (#5) Allocation, remaining:** a nested `shared data` sub-pattern errors loudly;
  construction-site `shared T {…}` syntax; implicit-allocation escape analysis; atomic
  refcounts (deferred to the job system).
- **[ROADMAP] (#7) Explicit SIMD** — `simd<T,N>` → `<N x T>`, then a data-parallel map over
  `pure`/`det` component arrays. Spec in `pkg/backend/llvm/SIMD.md`; blocked on const
  generics. Write elementwise emission once, parameterized by lane count with 1 legal.
- **[IDEA] Non-copyable types** (`@nocopy`) for handles where a second owner is a bug.
  Under refcounting this must mean "no implicit retain", so only `stack`/unique ownership;
  it implies move-only binding, no outliving capture, and `[v; n]` refused for n > 1.
- **[IDEA] A call-site transfer marker** (`consume(own x)`). `^` is taken; reopen only if
  E019 starts reading as a surprise.
- **[IDEA] `xs.copy()`** — a shallow `[x in self | x]` for `[]t` only, giving W019 and
  aliasing a fix to name. `copy`, not `clone`, since it is not recursive.
- **[IDEA] `[v; n]` evaluates `v` once per slot**, so `[[false; w]; h]` builds fresh rows.
  A `pure noalloc` operand keeps today's lowering; a deliberate alias moves to a
  comprehension; W019 narrows but stays. Measured 08/19: no shipped code uses an effectful
  operand.

### Borrow model (#8) — targeted checks, not a Rust borrow checker

**[DECIDED]** RC carries memory safety; close only the holes it leaves, with no lifetime
annotations.

- **[PARTIAL] (b) Borrows are second-class**: never stored or returned, with no accessor
  exception (`lyra-E093`, 11/03). Still open: captured by an escaping closure.
- **[IDEA] A type parameter shared by a module's functions.** Sheliak's 68000 core has ~40
  functions that each begin `<b> where b: Bus = (cpu: mut Cpu, bus: mut b, …)`: the bus is
  generic for monomorphised speed, and nothing lets a module say it once. A module- or
  block-level `where` (or trait objects, at a dispatch cost) would remove the repetition.
- **[IDEA] Borrow modes through function types.** A call through a function value passes by
  value, so `(mut i64) -> void` is refused (`lyra-E094`) and a by-reference or `own` function
  cannot be a value (`lyra-E082`). Honouring the type's modes at an indirect call would lift both.
- **[DEFERRED] (c) Exclusivity (`mut` XOR alias)** until the job system or resizable
  interior borrows force it. Leaning toward statement-scoped projections over a static
  container freeze.
- **[OPEN] (e) Observable aliasing.** `var b = a; b[0] = 99` changes `a` silently for `[]T`
  and structs holding one — even an immutable `let` global's, through a `var` set to it.
  `pure` now sees through such a local (10/19); the language rule itself is unchanged.
  Warning on every copy is too noisy; copy-on-write
  (`lyra_rc_drop_reuse` is already the uniqueness test) would make `xs[i] = v` allocate
  under `noalloc`, so it needs (c) first. Check whatever lands for (c) against this.

## Wider integers

- **[IDEA] Arbitrary precision as a stdlib `BigInt`**, never a primitive (it breaks
  trap-on-overflow). Zig-style arbitrary widths are skipped absent a concrete use.

## Foreign functions — `extern`

- **[DONE 11/02] Two declarations of one C symbol are compared by what crosses**: the emitted
  signature, its extensions and its plan, so an alias or nominal `type` meets the plain spelling
  (COMPLETED.md, 11/02). Pointers to two types are still refused; this IR's are typed.
- **[OPEN] Returning a C function pointer, or passing a closure to C.** Both need a way to
  call a bare code address; the `void *` context parameter covers captures meanwhile. A
  closure could cross as that pair — a trampoline and its environment — where C takes a
  `void *userdata` beside the pointer (who keeps the environment alive is the question);
  never as a bare pointer, which needs code made at run time, and executable memory the
  hardened runtime refuses without an entitlement.
- **[PARTIAL] `@link` search paths, static archives and macOS frameworks.** Search paths
  landed 09/26 as `@link(…, pkg: "…")`, asked of pkg-config. Still the build system's
  problem: a library with no pkg-config package, static archives, and macOS frameworks —
  where a manifest would start to earn its keep.
- Non-LP64 targets are unsupported by stated assumption; `CLong`/`CULong` is the grep
  target for a port.
- **[DONE 11/02] A buffer C keeps past the call stays to the end of its scope**: a call whose
  result carries a raw pointer pins what it borrowed, as `&xs[0]` does (COMPLETED.md, 11/02).
- **[DONE 11/11] A `let` binding a pointer keeps its initializer's temporaries** to its scope's end:
  `let p = word(7).cstring_ptr()` (COMPLETED.md, 11/11). Left: a pointer *reassigned* out of a
  temporary (`p = word(8).cstring_ptr()`).

## Const generics — a value as a type parameter

**[DONE 09/30, layer 0]** `let f<const N: i64> = (xs: ref [N]t) -> …`: integer value
parameters over `[N]T` in function signatures, N solved from the argument by the same
unifier as type variables (an `types.ArraySize` in the bindings map), one specialization
per size, a generic passing its own size on. LANGUAGE.md § Generic parameter lists.

- **[DONE 11/03] `N` as a value** in the body, `#[v; N]` included. (COMPLETED.md, 11/03.)
- **[DONE 11/03] A `const` parameter on a type** (`struct Ring<t, const N: i64>`), with `impl
  Ring<t, N>`. (COMPLETED.md, 11/03.)
- **[OPEN] A `const` parameter on a trait**, and `simd<T, N>` over the type form.
- **[DONE 11/03] Arithmetic in a size** (`[N + 1]t`): linear, solved from arguments.
  (COMPLETED.md, 11/03.)
- **[OPEN] A size no sum can write** (`[N * M]t`), and constraints on a value parameter (`where N
  > 0`), which wait on CTFE.
- **[OPEN] A turbofish value** (`f::<64>(…)`): the turbofish takes types today.
- **[DONE 10/29] A named `const` as an array type's size** (`[MAX_BYTES]u8`), folded by the
  driver. (COMPLETED.md, 10/29.)
- **[OPEN] A `const` whose initializer is computed, as a size** (`const SIZE = MAX * 3`) — the sum
  written in the type folds (`[MAX_FM_WRITES * 3]u8`, 11/03), which `std.chips.effects`' FM buffer
  could now use, but an initializer still has to be a literal.
- **[IDEA]** a named turbofish form `sum::<i64, N = 3>`, purely additive.

## Bounded stack buffers

**[IDEA]** A buffer with a **compile-time capacity and a run-time length** — `ArrayVec`'s
shape — so a `noalloc` function can build up a sequence whose size it does not know until it
runs.

The gap: `#[0; 4]` is a stack value and passes `noalloc`, while `[0; n]` is a heap box and
does not (`lyra-E016`, "a repeat literal builds a `[]T`"). A `noalloc` function that needs a
scratch buffer sized at run time has nowhere to go today.

- **The concrete case already works**, which is why this is an entry about generality rather
  than about a missing capability. A struct over a fixed array with a length beside it —
  `struct Buf { data: [8]i64, len: i64 }` — pushed through `mut self`, compiles and runs
  under `noalloc`. (`pure` is correctly refused: the write escapes to the caller, `lyra-E007`.)
- What is missing is **genericity over the capacity and the element type**: one `Buf<t, N>`
  instead of a hand-written struct per size. That waits on const generics above, and is the
  only reason this is not simply a library.
- Open: standard library or language form. Once `N` is a parameter a struct in
  `std.collections` needs nothing further from the compiler, and a language form would buy
  syntax and a name rather than a capability — so the library is the default answer unless
  something turns up that only the compiler can do.
- Open: whether the bound check folds. `push` tests `len >= N` every call, where a caller
  filling it in a counted loop often cannot overflow; the value-range pass already elides
  array bounds checks it can prove, and this is the same question asked of a field.
- **Not a VLA**, and not a runtime-sized `[N]T`. A size known only at run time is not a
  property of the array but of its type — `types.StaticArrayType.Size` is an `int`, and
  layout, ABI classification and instantiation keys all read it — so that is a dependent
  type rather than a relaxed check. The `alloca` spelling that would fit `noalloc` needs a
  sound escape analysis this language does not have (see Allocation, #5), grows the frame
  per iteration in a loop unless the backend brackets every scope with
  stacksave/stackrestore, and fails by moving the stack pointer past the guard page — a
  wrong answer that does not trap, on data rather than on a coding mistake, which is the one
  outcome the language is built to refuse. A capacity in the type avoids all three: it
  cannot escape any way a `[N]T` cannot, a loop reuses one slot, and overflow is a length
  test that traps.

## Compile-time function evaluation

**[IDEA]** Nothing here evaluates anything, and that is still true after 09/15. What a
`const` accepts has widened three times — conversions, struct literals, and the **float
builtins** (`const PHI = (1 + 5.0.sqrt()) / 2`) — but the walk behind it is structural, and
a `const` is inlined as its value *expression* at every use site and lowered like any other
code. The number comes from the optimizer, not from the compiler. The gate for real
evaluation would be the existing inferred `pure det`, with no new syntax; results must be
emittable constants.

- The risk is a second evaluator disagreeing with the backend: overflow (a diagnostic at
  compile time), float width and rounding, and termination (a step budget).
- **Float rounding now has a measured answer, and it is a split rather than a risk.**
  IEEE 754 *requires* `sqrt` correctly rounded, so every implementation agrees bit for bit;
  no mainstream libm is correctly rounded for `exp`, `log`, `sin` or `pow`. LLVM folds a
  libm call by calling the **host's** libm, so a folded `exp` is the build machine's answer
  and a cross-compile can differ in the last place. An evaluator therefore has to decide
  what it is matching — the host, the target, or a correctly-rounded ideal that agrees with
  neither — and that choice is the design, not a detail of it. `std/math/constants.lyra`
  takes the conservative half today: `SQRT_2` and `PHI` are derived, `E` and the logarithms
  are literals, and the line between them is exactly `sqrt`.
- **The `-O0` gap is the case for building this.** At `-O2` the calls fold and the constant
  costs nothing; at `-O0` nothing folds, and since a `const` is inlined at every *use*, one
  in a loop body is a libm call per iteration. Relying on the optimizer is not the same
  promise as evaluating, and only the second survives `-O0`.
- Ladder: a `const` from a `pure det` call returning a scalar/string → aggregate results →
  computed generic parameters.
- Driver: user constraint predicates, or a library needing to ship a precomputed table.

## The 68000 — Lyra for the Genesis

The route to Vega's engine (a Lyra game compiled for the console): LLVM's experimental M68k
backend, built by `vega/tools/llvm-m68k.sh`. **Probed 09/29**: the IR `lyrac --emit-llvm`
writes compiles with `llc -mtriple=m68k-unknown-elf -mcpu=M68000 -code-model=medium
-relocation-model=static` — the whole prelude, 64-bit and float included — and an `i16`
`pure noalloc` function comes out tight: each overflow check is one `bvs`, as the 68000
sets V on every add. What stands between that and a ROM:

- **[DONE 09/30] A target in `lyrac`**: `lyra.toml`'s `target = "genesis"` is read by
  `lyrac` and the LSP (09/29); `lyrac build` makes a cartridge (09/30: `pkg/rom` links,
  `runtime/genesis` starts it, `pointer_at` and volatile access reach the hardware).
- **[DONE 11/18] A struct holding a string links on the Genesis**: `runtime/genesis` defines a
  `free` that faults and never runs — without `malloc` every box is static — so
  `std.genesis.talk`'s `Line` holds its strings (COMPLETED.md 11/18).
- **[DONE 11/19] `cstring_ptr` on the 68000**: its interior-NUL check called `memchr` with an
  `i64` length, the 68000's C reading the high half, 0 — no check at all; the length is now
  C's `size_t` there (`cSizeType`), and `runtime/genesis` has a `memchr`
  (`TestGenesis_AStringsBytesAreRead`).
- **[OPEN] The Genesis hero's last dropped frames**: the field's wrap redraws both planes
  (4,000 cells, ~4.5 frames of the 68000's walk, the screen black) — keeping the planes and
  moving where map columns land in them would avoid it; and a text box opening on a frame
  whose vertical blank plays a music row overruns (~11 in 600 talking frames).
- **[OPEN] E085 named for a private callee**: a std function calling another module's private
  one was reported at the game's call as "`start` allocates" (E085) beside the E028 that was
  the cause; the E085 should not appear.
- **[OPEN] Sizes are still `i64`** (next item) — the reason a game's `[]T` could not work
  even with an allocator. Fixed arrays and scalars are what a Genesis program has today.
- **[PARTIAL] A Genesis layer in Lyra**: `std.genesis.vdp`, `.pad` and `.sprites` (09/30)
  run `examples/genesis/walker.lyra`. Next: DMA (needs a pointer's address as an integer),
  planes and scrolling (name tables, a tilemap loader), the window, 6-button pads, and the
  sound chips; then the engine layer over them (actors, animation from Vega's frames).
- **[DONE 09/30] Interrupt handlers in Lyra**: `@interrupt(vblank)` / `@interrupt(hblank)`;
  a `var` the handler writes is volatile everywhere. Still open: variables written by a
  function the handler *calls* (not seen — read them with `read_volatile`), masking
  interrupts around a critical section (`move #$2700, sr` from Lyra — `vdp.hold_vblank`
  covers the VDP's writes against the vertical blank, 10/06, but not an hblank handler's),
  and the level-2 external interrupt (the pads' TH line).
- **[OPEN] The LSP does not watch `lyra.toml`**: editing it takes effect on the next edit of
  a source file. Register a `workspace/didChangeWatchedFiles` watcher and re-publish.
- **[OPEN] A top-level initializer is not target-checked** (`let table = [1, 2]` at module
  level allocates at start-up): CheckTarget walks lambdas and methods only.
- **[OPEN] Sizes are `i64`**: array lengths, capacities and RC counts, and `malloc(i64)` is
  called with two longs. On a 16/32-bit CPU with 64 KB of RAM a length wants the target's
  word — a `usize`-like width chosen per target, which `SizeAndAlign` and the runtime's
  layouts must follow.
- **[OPEN] The runtime's host dependencies**: `main`'s `program_args` wrapper allocates, and
  panic writes with `write`/`exit`. A console needs its own entry and a panic that shows
  something and halts; `malloc`/`memcpy`/`memcmp` either come from a tiny runtime or are
  refused by a console profile (`noalloc` on the frame loop).
- **[OPEN] Compiler helpers**: 64-bit multiply/divide and soft float (`__muldi3`,
  `__muldf3`, …) — compiler-rt's generic C builds with the M68k clang and is permissive.
- **[OPEN] The M68k backend spills a loop's values to the stack** (10/06): the collision
  search reloads its bounds with `movem` each pass, ~400 cycles a collider, and a function's
  prologue saves eight registers. Probe `llc`'s register allocators and `i16` bounds before
  writing more Genesis loops around it; COMPLETED 10/06 has the profile.
- **[IDEA] A profiler in Sheliak**: master clocks by opcode address, named from the program's
  symbols — the throwaway build that found the 10/06 and 10/15 hot spots. `pkg/rom` would
  need to keep local symbols (it maps globals only) for the ROM's own map; 10/15 read them
  with `llvm-nm` from the program's object, offset by `main`'s address.
- **[OPEN] Untyped loop variables default to `i64`** (09/29) — emulated, and slow, on the
  68000. A console profile should steer to `i16`/`i32`, or make the default per target.
- **[OPEN] Memory-mapped I/O needs volatile reads and writes** (the VDP ports, the pads):
  LLVM may otherwise merge or drop them.
- **[DONE 11/03] `data` is a name wherever no type follows it**: `data()`, `data.f()` and
  `data = 4` parse at the start of a statement, the keyword now lexed by the scanner
  (COMPLETED.md, 11/03).
- **[OPEN] Eight more words cannot begin a statement as a name**: `type`, `alias`, `extern`,
  `struct`, `union`, `trait`, `impl` and `tuple` declare, as `data` did, so `type(1)` and
  `alias = 4` do not parse. `scan_data_keyword`'s look-ahead would serve most; `extern` and
  `impl` are followed by more than a capital.
- **[PARTIAL] LLVM `main` turns a volatile zero store into `clr`** (16c337766166, 08/25), which
  on a 68000 reads the destination first, fatal on the VDP's control port. The fix for main,
  with an `llc` test, is `tools/llvm-m68k-patches/upstream/` (checked 11/19). Left: send it
  upstream, then move the pin past it and rebase 0001–0022.
- **[OPEN] Report the small-code-model store upstream**: `counter = v` in C becomes
  `move.l (4,%sp), (counter,%pc)`, a PC-relative destination, under LLVM 22.1.8.
- **[OPEN] Report the dropped stack index upstream**: `(stack object + index)` was
  addressed as the object alone (`matchAddressBase` set an index beside a frame-index
  base, which `hasIndexReg` does not see). Patched locally by
  `tools/llvm-m68k-patches/0001`; check `main` for the same code before reporting.

- **[OPEN] Patch 0004 upstream**: reported as llvm/llvm-project#232869 (10/16, the fix
  suggested in it). Drop the patch once a fix lands past the pin; a pull request with an
  `llc` lit test is the next step if nobody takes it.
- **[OPEN] Report the `fastcc` demoted-return mismatch upstream**: a function returning an
  aggregate too big for registers, made `fastcc` by the optimizer, read the hidden pointer
  from `d0` while its caller passed it in `a0` (10/15). Lyra moves every aggregate through
  memory on the 68000 since (COMPLETED.md 10/15); a reduced IR case would settle it.
- **[PARTIAL] `std.chips.music` on the 68000**: the hero's vertical blank handler, theme and
  all, runs ~51 lines a frame and at most 171 on a pattern's first tick (from 55 and 302,
  which overran the frame; the player 11/16, the backend's 0007–0011 the same day). What is
  left is how much the M68k backend spills — `sound` keeps a 340-byte frame — so a note
  costs thousands of cycles, and a song starting notes on all thirteen channels at once
  could still take most of a frame. Between rows the theme is 2.6% of a frame since 11/18
  (voices at rest stay so); a row is 9–17%, mostly blank cells read a channel at a time — a
  mask of each row's channels with something in it, in the tables, would skip them.
- **[PARTIAL] The channel loop's spills on the 68000** (11/16): stack-relative
  instructions were 18% of the hero's vertical blank, now 15% (6.3 lines of 41.5). They
  were the loop's induction variables — strength reduction in `llc` kept `k` as a word, as
  a long, a pointer into `starts` and one into `voices`, and an end pointer, three of them
  on the stack, each reloaded, bumped and stored every pass. The pattern starts now live in
  each channel (`MusicChannel.start`), one pointer fewer. Left: the long `k` beside the
  word one (counting in `i32` made it worse), and the latch bumping the channel pointer
  through a data register (`move.l %a3, %d0; add.l #80`; is CMPA missing?). Worse when
  tried: `is_held` asked once a pass, counting in `i32`, `-disable-lsr` (COMPLETED 11/16).
- **[DONE 11/16] Post-increment on the 68000**: `(An)+` loads and stores, chosen by loop
  strength reduction where every stream can use one (`tools/llvm-m68k-patches/0018`,
  COMPLETED 11/16). `send_colors`' loop is one MOVE, a SUBQ and a branch.
- **[DONE 11/17] Cheaper extensions on the 68000**: an any-extension is no instruction, a
  zero extension elsewhere or from memory `moveq #0` and the move, 8 to 16 bits `and.w`
  (`tools/llvm-m68k-patches/0021`, COMPLETED 11/17). 38 `and.l #65535` are left, in place.
- **[DONE 11/17] Spills ahead of the flags on the 68000**: a reload between a compare and
  its branch is a MOVE above the compare, not MOVEM (`tools/llvm-m68k-patches/0022`,
  COMPLETED 11/17). 48 single-register MOVEMs are left.
- **[OPEN] The M68k backend, smaller items** (after 0007–0022): the 37 `neg.b` left,
  booleans combined (`&&`, `^`) before a branch; 118 `and.b #1`, mostly a bool masked as it
  is stored; the 37 flag saves left, where the compare reads the copy's destination; the 79
  copies from address to data registers left (a pointer compared, `cmp.l` wanting a data
  register where CMPA would do); a frame address stepped twice (`lea (5295,%sp), %a2; lea
  (1,%a2), %a0`); ALU operations reading `(An)+` (`add.w (%a0)+, %d0`), which 0018 gave only MOVE; and
  `movea.l`, which the copies 0011 makes print but LLVM's own assembler refuses
  (`move.l %d2, %a0` assembles) — only `-S` output is affected.
- **[OPEN] `-verify-machineinstrs` refuses `draw_with$GameArt`**: "MBB has allocatable
  live-in" right after instruction selection, in the pinned LLVM without our patches too
  (likely a select pseudo's flags). It is why the verifier cannot judge a patch on a whole
  game. Its first complaint, byte registers in word spills (`dma_to_vram`), 0020 fixed.
- **[DONE 11/16] A pointer stepped through a data register**: `lea (d16,An), An` now
  (`tools/llvm-m68k-patches/0019`, COMPLETED 11/16).
- **[DONE 10/16] A Genesis program inlined less crashed**: a `fastcc` struct return popped a
  pointer passed in a register (`tools/llvm-m68k-patches/0004`, COMPLETED 10/16).
- **[DONE 10/16] clang segfaulted compiling a copy of Sheliak**: a global's 320 KB
  initializer built on the stack and stored as one value (COMPLETED 10/16).
- **[OPEN] `-Os` fails for the Genesis**: this LLVM's `opt` refuses `default<Os>` ("use O2 with
  the optsize attribute"); the backend would mark every function `optsize` instead.
- **[DONE 10/16] Same-named types in two modules confused method calls**: refused as
  ambiguous, and generic methods sharing one body (COMPLETED 10/16).
- **[OPEN] The Genesis DAC's pitch on hardware**: the Z80 driver plays 0.5% flat in Sheliak
  (the bus held while the frame is queued), and a real Z80's bank-window reads wait about
  3 T-states more, which Sheliak does not model — about 1% more. Measure on a console, then
  correct `Z80_RATE` or model the wait in Sheliak.
- **[IDEA] The DAC past 64 KB and past 11.5 kHz**: the driver counts a sample in 16 bits and
  plays at a fixed 11,473 bytes a second, so a long voice clip is cut and a 32 kHz drum loses
  its top. A count of 24 bits, and a faster loop with the queue every other byte.

## Large aggregates

- **[DONE 10/11] A large aggregate returned by value** — through an `sret` slot now, with
  `memcpy`/`memset` for large copies and zero-fills (COMPLETED.md 10/11, `sret.go`).
- **[DONE 10/11] A large aggregate passed by value** — a pointer to a copy the caller makes
  as the argument is made (COMPLETED.md 10/11, `sret.go`).
- **[DONE 10/11] `sret` on the 68000** — not the M68k LLVM: a libc `memcpy` declared with an
  `i64` length, read as 0 by a 32-bit `size_t`. LLVM's intrinsics now (COMPLETED.md 10/11).
- **[OPEN] A function of a `ref` parameter passes for one of a value** (11/19, Termina):
  `Menus { of: menus_of }` with `of: (s) -> …` and `menus_of = (t: ref Term) -> …` checks,
  and the call hands the `Term` by value where an address is read — a segfault at start-up.
  Refuse it (or adapt it), as lyra-W031's advice to add `ref` makes it easy to write.

## Builds in parts (`lyrac`, 10/29)

- **[OPEN] The backend tests compile IR with no data layout**, as lyrac did before 10/29 —
  an `i128` slot is 8-aligned there. Give `compileCached` the target's layout as
  `cmd/lyrac/datalayout.go` does.
- **[OPEN] The front end is not cached.** A rebuild of Vega with nothing changed is 16s (36
  before 10/30's fixes), about 15 of them parsing, checking and lowering every module again;
  caching a module's analysis needs its dependencies' interfaces as keys. Cheaper first:
  parse a module directory's files in parallel (3s of parsing is serial), and memoize
  `resolveForLayout`'s instantiations (4s of lowering).
- **[OPEN] Large aggregates are still built as whole values**, then split back to memory by
  `copyLargeAggregates` (COMPLETED.md 10/30). Lowering a struct literal or record update
  straight into its destination would make less IR to start with.
- **[OPEN] Parts for other platforms, apps and live builds**: each builds whole. Cross builds
  need the platform's ThinLTO linker (lld for Linux, ld64 for iOS); `--live` relinks its
  generations from one module.
- **[OPEN] A large program part.** Specializations and glue of the whole program are
  `p.<k>`, by name, and change with any code that instantiates; a specialization could go to
  the part of the module asking for it. (Closures go to their module's since 10/30.)

## Building for other platforms

`std.game` runs on every platform SDL3 does; `lyrac` builds for its host alone (Vega's modern
target, 10/11). In order:

- **[DONE 10/12] A target descriptor and `--target`** — `pkg/target`'s platforms; iOS, the
  Simulator and Linux built from a Mac and the suite run on each (COMPLETED.md 10/12). SDL3
  and `bindings.audio` are built into `<root>/lib/<platform>/` for iOS, the Simulator and
  Linux (`tools/sdl3-*.sh`, `build.sh`; COMPLETED.md 11/11). Left: the other bindings' C
  halves (`ui.sdl3`'s wake, hit test and dialog, `menubar`, `imgui`) per platform, so a `ui`
  program builds for them too.
- **[OPEN] iOS** — SDL3 for iOS links (`tools/sdl3-ios.sh`), and a program over it is an app
  started through `SDL_RunApp`, playing in the Simulator frame for frame as on the Mac, full
  screen with an on-screen pad, and signed for and run on an iPhone (10/12: installed,
  launched and stopped by `devicectl`; a device needs Developer Mode on), and Vega builds and
  runs one there (File > Platform; `lyrac run --progress` ends `100% running`, and a killed
  run ends its app). Left: the pad and leaving the app checked by hand on a device, and
  `bindings.menubar`/`imgui` built per platform.
- **[OPEN] Android** — `aarch64-linux-android` is AAPCS64 too; the NDK's clang, a `.so` run by
  SDL's Java activity, an APK.
- **[OPEN] Windows** — `abi.Win64` (1/2/4/8-byte aggregates as integers, else by pointer, no
  `byval`), then the POSIX pieces the runtime and std call (`opendir`, termios, `getentropy`,
  `clock_gettime`, `localtime_r`, std.io's `open`/`mkdir`/`readlink`).
- **[OPEN] The web** — the backend's 64-bit pointers and `i64` `size_t` (`layout.go`'s
  `pointerSize`, the libc declarations, `coro.size.i64`) need a per-target width first.
- **[OPEN] Z80 code speed**: arithmetic on any pair and fixed spill slots took a scene from 34,400 T-states to 25,100. What is left is checked adds and copies; a song's row (30,000–55,000) is what still drops frames. Measure with `smscheck --work on`, by T-states rather than instruction counts.
- **[OPEN] Share Z80 fixed spill slots**: each function keeps its own for good, 184 bytes in the demo. Functions never active together could overlay them, as a large game may need the RAM.
- **[OPEN] A const passed to a generic `ref` parameter**: `p.go(X)` with `go<d> where d: R = (self: mut, t: ref d)` and `const X: T` fails `lyrac` with `assignment to unbound identifier "X"`. Passing the value literally works.
- **[PARTIAL] A Z80 backend, for new Master System and Game Gear games**: `target = "sms"` builds games up to 1 MB with `@banked` tables, and Vega generates them, with PSG effects and songs (`tools/llvm-z80/README.md`, `vega/todo.md`). Songs play on `std.sms.music`. Speed left: an entity on a map is about 25,000 T-states of a 59,736 frame standing and 48,000 walking right.

## Target introspection

- **[IDEA] `size_of::<t>()` / `align_of::<t>()`** (plus stride) — answerable from
  `SizeAndAlign`, needing only a value-argument-less turbofish call shape.
- Target predicates (`is_x86`, `simd_width_of`) wait for real cross-compilation; `lyrac`
  has no notion of a target.

## Constraints are ordinary Lyra

**[IDEA]** A constraint becomes a `pure det` predicate with the value as `self`
(`type Lane = i64 where power_of(2)`), and the keywords are rewritten in the prelude:
`range` → `at_least`/`at_most` (retiring E034), `values` → `one_of([...])`, `step` →
`congruent(offset, n)`. `pattern` stays a builtin, declared with `@builtin(Pattern)`.

- Do all of them, or a user's own `step` is silently read as the builtin.
- Phase 1: prelude forms marked `@builtin`, same diagnostics; user predicates checked at
  run time only. Phase 2: CTFE adds their static rung.
- Consider deleting `precision(...)`, which nothing reads. Open: how a predicate supplies
  a good message. Multi-value relationships stay out of scope.

## Traits

- **[DONE 11/09] Fixed-point types, `fixed<I, F>`.** (COMPLETED.md, 11/09.)
- **[OPEN] The game runtimes hand-roll their 8.8.** `std.genesis.entity`, `std.sms.entity` and
  what Vega generates hold 256ths in `i16`/`i32`; moving them to `fixed<8, 8>`/`fixed<24, 8>`
  needs a measure of each trap and multiply first, on a frame.
- **[OPEN] A fixed value isn't a `HashMap` key** and has no range facts: `Hash` isn't generated
  (`std.collections` is outside the prelude), and every check on a fixed value stays.
- **[OPEN] A fixed-point format with a `const` parameter** (`fixed<N, 8>`): the grammar takes
  literals, and no program has wanted one; would need generic impls of the prelude's traits.
- **[DONE 09/23] Overlapping impls are ranked.** A more specific target wins by
  subsumption; incomparable targets stay ambiguous and ranking never reaches across traits.
  Identical targets are still `lyra-E037`. (COMPLETED.md, 09/23.)
- **[DONE 09/28] A written trait name needs its import.** Impl heads, bounds, supertraits
  and `Trait::method` resolved an unimported public trait, and W004 counted none of them as
  a use; a private trait now says E028. (COMPLETED.md, 09/28.)
- **[DONE 09/28] `Result<void, E>` has an `Ok`: `Ok()`.** A constructor applied to
  nothing builds a void payload; constructor arity is checked at last. (COMPLETED.md.)
- **[DONE 09/28] `lyra-W018` no longer advises `pure` on a trait against its signature.**
  Silent for a `mut`-parameter method; impl-only advice when a sibling impl has effects.
- **[DONE 09/28] A constructor wrapping a partially-solved one takes its context.**
  `Some(Ok(5))` under `Maybe<Result<i64, string>>` is matched argument-wise and narrowed.
- **[DONE 09/28] A construction with no context is lyra-E073**, naming the open parameter;
  a constructor turbofish (`Ok::<i64, string>(5)`) is read at last.
- **[DONE 09/28] Branches that each solve half are joined** (`if`/`match`,
  `typechecker/join_partial.go`).
- **[DONE 09/28] …at any depth**: `Some(Ok(1))` beside `Some(Err("x"))` merges through
  the payloads (`settleOpenArguments`).
- **[DONE 09/28] `if let … else …` is a value where a block's value is used**, as the
  `match` it means; any other statement tail there is refused by the typechecker.
- **[DONE 11/02] An unannotated function ending in `if let … else …` is its value**, as an
  `if` is: branches that disagree are refused, where a `void` context is not asking
  (COMPLETED.md, 11/02).
- **[DONE 09/28] Bound-call effects group impls by trait identity**, not name: no false
  E007 from another module's same-named trait, and an impl written through an alias counts.
- **[OPEN] A partial ordering for floats.** A second `PartialOrd`-style type vs a widened
  `Ordering`; deferred until something needs it. A bit-pattern `total_cmp` for sorting
  floats is also unbuilt (`sort_by` with a comparator works meanwhile).
