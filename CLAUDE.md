# lyra (Go) — Project Context

The Lyra compiler: parser, AST, type system, collector, typechecker, standalone checker
passes, LLVM backend, LSP server and CLI. Go module `github.com/Lyra-Language/lyra`.

Never create a git commit or push unless the user explicitly asks in their current message.

**This file is a map and records rules, not history.**

- What the language *does*: [`LANGUAGE.md`](LANGUAGE.md).
- Open work: `todo.md`. Finished work and the reasoning behind it: `COMPLETED.md` (an item
  citing "the Completed entry" means that file).
- Package depth: the `README.md` beside each package (see [Package map](#package-map)).
- Read [Rules and hazards](#rules-and-hazards) first.

The grammar is a local dependency (`replace` → `../tree-sitter-lyra`). After
`npx tree-sitter generate` there, **always `go clean -cache` before `go test`**, or Go serves
the stale compiled C parser.

## Data Flow

```
source text
  → pkg/parser                        tree-sitter CST (*sitter.Tree)
  → pkg/analyzer/collector            CST → *ast.Program + *symbols.SymbolTable
  → pkg/analyzer/checker              standalone AST passes (e.g. use-before-declaration)
  → pkg/analyzer/typechecker          AST → *typetable.TypeTable + []TypeError
```

The full pipeline is `pkg/driver` (below). The LSP runs it on every change.

## Rules and hazards

Each of these produces something that looks like it works. Other docs cite them by number.

1. **After changing `grammar.js`: regenerate, `go clean -cache`, then test.** Go does not hash
   `#include`d sources. Push the grammar repo, its regenerated `parser.c` included, before
   `lyra` code depending on it — CI builds the remote's committed `parser.c`.

2. **Nil-check an optional field lookup before calling anything on it.**
   `ChildByFieldName`/`cst.Field` return a real nil for an absent optional field, and
   `ChildCount`/`Child`/`Kind` on it **hang inside the CGO binding** rather than panic. See
   `pkg/analyzer/collector/README.md`.

3. **Never return a nil expression node into the AST.** On an unrecoverable value error, emit
   a diagnostic *and* return a placeholder (it also keeps one mistake to one diagnostic). A
   nil `ast.Expression` is a typed nil that slips past `== nil`. A block skips nil statements.
   - `CollectExpression`/`CollectStatement`/`CollectPattern` pass results through
     `ast.TrueNil`, and list sites (call arguments, array/tuple elements, comprehension
     guards, struct field values) drop a nil (`appendCollected`) — but a placeholder is still
     the right answer: a dropped element costs a second, misleading arity diagnostic.
   - **A value error inside an expression is live in every position an expression is**, not
     just the `let` it was tested in. `TestValueErrorInAListReportsOnlyItself` pins "one
     error, no crash" for list positions.
   - **A dead error path is live after the next grammar change.** tree-sitter recovers with an
     `ERROR` node, not a partial named node, so missing-required-field guards rarely fire;
     what does reach them is a structurally valid token whose *content* the collector
     validates (e.g. a broadened escape token). `pkg/driver/malformed_input_test.go` is the
     standing check.

4. **Resolve top-level names only through the `Lookup*` accessors**, never by indexing
   `SymbolTable.Types`/`.Functions`/`.Traits`. Same reason `recordedType`,
   `types.StripNewtype`, `slotIsOwning`, `types.IsByRefParam`, `types.CollectTypeVars` exist:
   one predicate so passes cannot drift.
   - All three maps are keyed `<module>::<name>` (`DeclKey`; entry module is `::name`).
     `declKey(name, loc)` resolves: the asking module's own, an import (aliases followed), the
     prelude's export, then any program-wide export. A *written* unimported type **or trait**
     name is refused via `ResolvedReachably` + TypeRefs (`checkWrittenTypeNames` asks both
     lookups; every written trait position records into TypeRefs). Unresolvable names pass
     through unchanged (the backend's `Maybe$i64` relies on it).
   - Prefer `LookupTypeFrom`/`LookupTraitFrom`/`LookupFunctionFrom(name, loc)`. Bare
     `LookupType(name)` answers the program-wide meaning and is wrong inside a module that
     declares its own.
   - A key is not a source name — user-facing text reads `decl.Name`.
   - **A visibility question is not answered by an import list.** UFCS candidacy asked
     only whether the callee's module was imported, which let another module's *private*
     functions collide with prelude methods; it asks `ExportingModules` too (09/22).
   - A `pub` check asks about the declaration a reference *resolved to* (`declVisibility`);
     inside the table use `BindingIn(module, name)`, not `BindingOf(name)`.
     `DeclaringModule` is last-writer-wins.
   - Traits too: `checkImplCoherence` keys on the resolved `*ast.TraitDeclStmt`. **A pass
     with no symbol table must have one threaded in**, never build a local by-name index (the
     purity pass did, and impls inherited another module's trait's effect bound).
   - Layout resolves a struct/union's field types from **its declaration's** location:
     `declarationSite` in the typechecker (`hasCLayout`), `resolvingFrom`/`declLocOf` in the
     backend (`resolveForLayout`), not the site being lowered.
   - **A name written inside a declaration is stamped with the key its own module resolves
     it to** before anything reads it (`UnresolvedType.Key`, `stampNames`): a type's fields and
     payloads (`stampDeclaredNames`) and a trait's method signatures (`stampTraitSignatures`),
     which every impl and call reads from its own module. Unstamped, a trait's `Color` was
     unknown in an impl's module and ambiguous where two modules export one (11/17).
   - Backend `namespaceCallee` must not test membership with `DeclaringModule` and read
     `l.funcs[name]`.
   - A comment asserting "a top-level name is program-wide unique" is a bug waiting.
   - **A type is program-wide — unkeyed — only if its name is declared once**
     (`KeyAmbiguousTypes`). An exported type beside another module's private one of the same
     name was left unkeyed, and inside that module laid out as the private one (09/30).
   - **Receivers and specializations are told apart by that key too.** A written `self`
     type is keyed from its function's module (`keyedReceiver`) and the unifier refuses two
     different keys (`nominalIdentity`), and a generic receiver method's discriminant is the
     key where the name is declared twice (`receiverDisc`) — named by head alone, two modules'
     `Player` made `p.bump()` ambiguous, and their generic methods shared one emitted body
     in silence (10/16).

5. **The backend errors loudly rather than emitting wrong code** — including repeating checks
   the front end made. "Loudly" also means no llir panic and no clang error: `ir.NewPhi`
   accepts mismatched incomings (checked in `joinPhi`, for `if` and `match` merges) and
   `ir.NewStore` panics on mismatch (checked in `aggregateSpill`). Any site building an
   instruction from another pass's value owes a check naming the construct and location.

6. **ASan works only because the test harness adds `sanitize_address`** to every `define`.
   Without it the ASan tests pass vacuously. See `pkg/backend/llvm/README.md`.

7. **`build/std` is a symlink, not a copy**, and the std root is the directory *containing*
   `std/`. Staleness here presents as a behaviour difference.

8. **A `switch` over AST node kinds or composite types needs a case for every one that can
   hold a child — a missing case is silent and its symptom remote.** When adding a node or
   type kind, grep the switches over it; when fixing one, check its siblings in the same file.
   - **Copies drift even at two, and can agree and be wrong together** (all purity ladders
     charged builtin methods nothing, wrong for allocating `slice`). Copies that disagree can
     be a soundness hole: purity now has **one** walk, `bodyEffects` over a `callable`, with
     enforcement re-running it through `callable.reportPure`.
   - **A generic type's arguments are contained by value**, and a walk that skips the kind
     misses them. `collectByValueNames` had no `ParameterizedType` case and called the kind
     "bounded by construction", so a cycle through `Maybe<Expr>` escaped `lyra-E014` — and
     the ownership pass, which *documents* E014 as the invariant it rests on, walked the
     cycle until the stack was gone, swallowing the diagnostics already produced (09/23).
   - **Two switches can disagree about a case neither names** (`nominalHead` lacked
     `*ConstrainedType` while `types.HeadName` gives a newtype a head).
   - **Adding an expression kind: grep for the kind it is a variant of.** List every file
     mentioning `ArrayLiteralExpr` and check each for `ArrayRepeatExpr` (eight past misses).
   - **A binder is its own family** — parameters, `match` arms, loop variables,
     destructurings, comprehension clauses. A binder a walk doesn't know reads as a capture.
   - **A bare `string` field is invisible to every walk** (`VarReassignmentStmt.Name` hid a
     write-only capture → backend nil deref).
   - **Declaration kinds**: `pkg/ast/exhaustive_test.go` parses switches and checks registered
     mirrors of `walkExprChildren`/`walkStmtChildren` and every `declarationConsumers` switch
     against `declarationKinds` (a statement with a `Doc` field is a declaration). An
     exclusion is a claim written beside its reason. Registering a new *consumer* is still
     manual. Better than registering a mirror: delete it (`ast.RewriteStmt`, `ast.WalkStmt`).
   - **Type kinds have no checklist.** The walks that must reach *every* composite are
     resolution (`resolveTypeWith`), layout (`types.SizeAndAlign`, `resolveForLayout`),
     substitution (`Substitute`, `CollectTypeVars`, `mentionsGenericParam`, ownership's
     `substituteTypeVars`), retain/drop (`emitOwnedValue`), `mentionsTypeVar`, and
     `resolveInstantiation` (`backend/llvm/generic_types.go`). Container-shaped switches
     (`elementType`, `isByteArray`, `iterableElementType`) rightly lack pointer cases.
     **Probe behaviours** (put the type in a struct, array, closure, comparison, match,
     generic) rather than reading switches — most switch-list hits are false leads.
   - **Every rung reading a value's type strips newtypes itself, resolving between strips**:
     `stripNewtypeResolving`. A binding's type may arrive as a bare declared name, and a
     generic newtype's base must be resolved to see the next wrapper. Annotated array
     bindings keep the wrapper recorded; indexing and assignability both depend on it.
   - **An annotation keeps an `alias`'s *name*** (only the typechecker's own resolution
     expands it), so a predicate asked of a name — `IsManaged`, `IsDynamicArray`, a
     `LambdaType` test, a receiver's head — must be asked again of what the name resolves
     to. Missing that made `let ys: A = [1, 2]` over `alias A = []i64` a use-after-free and
     `self: A` uncallable as a method (10/07). The backend's `stripNewtype` strips aliases
     as well as newtypes; the typechecker's `expandAliases` expands only aliases.
   - **Sibling constructs are a pair**: `if` and `match` both push their join down via
     `propagateExpectedType`, tested together (`TestExec_IfBranchesJoinTheirUntypedWidths`
     and its match twin).
   - **A pass over the merged program sees every module's top level at once**; name
     questions go through the `SymbolTable` (`CheckShadowing` uses
     `SymbolTable.ModuleExports`: own module, admitted imports, prelude exports).
   - **Paired walks are fixed in one change, or merged**: retain/drop are one
     `emitOwnedValue(…, retainWalk|dropWalk)` (`owned_walk.go`). Equality is a different walk.
   - **A copy that admits it is a copy is still a copy** — call `types.Substitute`.
   - **A memory-safety test can pass because the code does nothing** (a weak-cycle test
     passed by leaking).
   - **A construct two passes misread is the construct's fault.** When a pass mirrors
     another, check the original (`let … else` in `CheckUseAfterMove` and `CheckMustRelease`).

   Single answers — use, don't re-derive:

   | question | the one answer |
   |---|---|
   | type variables a type mentions | `types.CollectTypeVars` |
   | resolve a type (reporting or quiet) | `resolveTypeWith`, behind `resolveType`/`resolveTypeIfKnown` |
   | is this tail a value or a statement? | `checkExprForEffect` |
   | a block's last statement where its value is used (`if let` as a value, no-value tails) | `valueTail` / `tailWithoutValue` (`typechecker/block_tail.go`) — both `checkBlock` and `checkBlockReturn` ask |
   | did this expression produce a value? | `isVoidResult` (nil **and** void-typed `ir.Call`) |
   | does this value transitively own a reference? | `ownership.OwnsManaged` |
   | is that sharing observable? | `ownership.SharesMutableState` |
   | substitute type variables | `types.Substitute` |
   | a node's children | `ast.WalkStmt`/`ast.WalkExpr` (`…Children` skips the node) |
   | a place rooted at another module's global (`lib.queue[0]`), whose root identifier is a namespace | `namespacedPlace` (typechecker: ask the binding, never infer `lib`); `namespaceGlobalSlot` (backend: its storage) |
   | statement expressions ownership must see | `ownership.analyzer.stmt` — **all** statement kinds |
   | rewrite expressions in place | `ast.RewriteStmt`/`ast.RewriteExpr` |
   | see through a newtype | `stripNewtypeResolving` (typechecker); `stripNewtype` (backend — aliases too) |
   | expression at a position | `findExprAtPos` (`cmd/lyra-lsp/hover.go`) |
   | a pattern binding's type (no use in hand) | `TypeTable.Binding(loc)`, via `recordBindingType` |
   | what a name means at a use in a body (parameter or a local shadowing it) | `paramAt` / `lookupAt` (`typechecker/name_resolution.go`) — never `paramTypes[...]` or `scope.Lookup` alone |
   | every name a function body binds (not its parameters) | `captures.BodyBinders` |
   | bind a generic type's arguments | `ast.BindGenericParams` |
   | what a value holds inline | `ownership.eachComponent` |
   | retain or release what a value owns | `emitOwnedValue` (`backend/llvm/owned_walk.go`) |
   | push a context type onto a value (width + `shared` flavor) | `propagateExpectedType` |
   | does storing this value here cross the flavor boundary? | `checkAllocationCompat` (both sides written) **and** `checkStoredFlavor` (one side unwritten) — a new storing position needs both, and the second walks the expression |
   | may a context that names a type variable be offered as one? | `mentionsNoTypeVar`, except where the variable is an enclosing generic's own — a type in its body, as `plantableVars`' are: `rigidTypeVarsAt(loc)`, which leaves out a call argument's still-open callee variables (`unsolvedContextVars`). A lambda elaborated from a type the program wrote (a binding, a field, a payload, the expected type) goes through `elaborateLambdaInScope`, which plants them |
   | infer an expression quietly, its errors thrown away, to infer it again later | `TypeTable.Journal` / `EndJournal(mark, forget)`: forget what the quiet attempt cached when it said anything, or the second finds it cached and reports nothing |
   | did this operand diverge? | `diverged(v, block)` (`backend/llvm/trap.go`) |
   | where a trap says it was | `whereArgs(block)` (`backend/llvm/trap.go`): `l.here`, set through `l.at(loc)` — or, in a `@track_caller` function, the place its caller passed (`callerPlace`). A call to one passes `callerPlaceArg` (`callLyra` does it; a hand-built call to a Lyra function goes through `callLyra`/`callLyraAt`, never `NewCall`) |
   | is this CST node a comment? | `cst.IsComment` |
   | spell a type for a person (a diagnostic, a hover, a doc page) | `types.Source` (`types.SourceSettled` for a signature, `types.SourceAnnotation` for an annotation the editor shows or inserts) — **never `String()`**, which is mangled into symbols and spells `DynamicArray<u8>`. The typechecker's sink (`addErrorCode`) renders any `types.Type` argument itself, so pass the type, not a string made from it |
   | a constructor's payload fields (a lone `void` is none — `Ok()`) | `DataTypeConstructor.FieldTypes` |
   | a type's LLVM type | `lowerType` (`backend/llvm/lower_types.go`) — **a `void` value is `{}`**; only what a function returns is LLVM's `void`: `lowerResultType`. Is it void? `isVoidType`, under the substitution and through an alias — never a test of the written type. `lowerExpr` makes a void call's value (`voidValue`), a constant, so consumers need no case; beside a value in an `if` or `match`, it makes the statement valueless (`voidBesideAValue`) |
   | what a name written through a namespace means (`shapes.Circle(2)`, `p: shapes.Pt`, `lib.RGB`) | a type's dotted name in `declKeyIn`; a constructor, literal or pattern erased by the driver (`eraseQualifiedNames`) with its module recorded at its location and on the node (`Namespace`), read by `declKey` and `DeclaringDataType` — `ast/symbols/qualified.go`. A constructor imported under an alias (`KeyDown as SdlKeyDown`) is recorded the same way, erased by `eraseConstructorAliases`, its alias kept on the node (`Alias`), so it stands beside another `KeyDown`. An all-caps value (`lib.LOUD`, `vdp.SCREEN_WIDTH`) is collected as the `MemberExpr` it always was; the driver turns one naming the namespace's constructor into it (`qualifiedConstructorValue`) |
   | the bytes a value takes by value (a layout, a parameter's copy) | `types.SizeAndAlign` (`pkg/types/layout.go`; the backend's `SizeAndAlign` delegates); for a type as written, `TypeChecker.ByValueSize`, which resolves each aggregate's components from its declaration |
   | a `[]T` buffer's bytes per element (never zero, so no `malloc(0)` or `realloc(p, 0)`) | `bufferStride` (`backend/llvm/layout.go`) |
   | a load, store or phi of a value taking no space (ASan crashes on the first two, clang 15 at -O0 on the phi) | none emitted: `dropZeroSizedValues` removes them once the module is built (`backend/llvm/zero_sized.go`) |
   | declare a libc function the runtime calls | `declareLibc` / `declareLibcVariadic` — **never `module.NewFunc`**, which a program's `extern` of the same name collides with |
   | store, copy or zero a possibly large aggregate; call a Lyra function | `storeAggregate`, `zeroFill`, `sizeOf` (LLVM's size, padding included — never a sum of fields), `copyBytes`/`zeroBytes` (LLVM's `llvm.memcpy`/`llvm.memset`, right on a 32-bit target — never a declared libc `memcpy`), `callLyra` and `copyForParam` (`sret.go`): a large aggregate is returned through memory, passed as a pointer to the caller's copy, and never moved as a whole value — what a site still moves whole, `copyLargeAggregates` (`aggregate_copies.go`) rewrites once the module is built, keeping when memory is read |

9. **A name does not identify a declaration, or even one function.** Keys are
   module-qualified (rule 4) and a receiver-overloaded name maps to several declarations. To
   answer "what does this call call?" read `TypeTable.Callee(call)` first, then
   `LookupFunctionFrom`. Backend: `l.funcs` keys overloads by declaration with the receiver
   head in the symbol; `l.globals` slots are keyed by funcKey, named per module, resolved by
   `slotFor`.
   - **A filled-in default is its declaration's node inside the caller's AST**
     (`TypeTable.IsDefault`): `applyDefaultArguments`/`applyDefaultFields` append it to
     the call or literal, but its names are its declaring module's. A struct field's default
     that binds nothing (`None`, `[None]`, `(None, 0)`, a struct literal) is a fresh copy per
     literal (`ast.CopyBindingFree`), since a generic struct types it differently at each —
     still marked a default; one that binds (a lambda) is the declaration's one node, shared by
     every literal, so **a walk listing lambdas meets it once per literal** and must dedupe
     (`collectNestedLambdas`). A pass matching names
     against the function it walks must skip it — the typechecker infers it in its module's
     scope (`inDeclaringModule`), the backend lowers it with the locals hidden, ownership's
     last-use walks, use-after-move (its `own` arguments too), captures (the read walk and
     the program-wide one) and `@must_release` skip it, the value-range pass evaluates it
     from an empty environment (**it is one node for every caller**, so a caller's fact
     proves it safe for all), and purity walks it with each name looked up past the
     caller's frames (its effects are still the caller's). A new by-name pass needs the
     same.
   - **A by-name set consulted where the enclosing scope is the question fails silently.**
     `l.locals` must not decide a desugared UFCS callee (`data.data()` on a parameter named
     `data`) — ask `Callee` first (`calleeIsDeclared`). `captures.globalNames` subtracts a
     global only where `analyzer.outer` (the enclosing binders) doesn't shadow it, and a
     namespace import (`isNamespace`) likewise.
   - A trigger may need a *sibling file of the same module*. When reductions keep failing,
     stop reducing and instrument.
   - **Allocation flavor rides the expected type**: `propagateExpectedType` is the one walk
     pushing width and `shared` flavor from every context (binding, return, argument,
     reassignment, field, payload, element). A new context is one call to it.

10. **Positional argument indexing is one AST shape from wrong.** Purity reads
    `call.Arguments[idx]` against `callableParams`; a receiver outside `Arguments` shifts every
    index and silently disables effect bounds. Trait methods use `methodArgumentAt`; UFCS
    desugars the receiver into `Arguments`. Prefer the desugar.

11. **A desugaring can rebind a parameter.** `desugarClauses` turns multi-clause functions
    into `match (p0, p1)`, and a clause may rename a parameter; `addMatchAliases` maps arm
    bindings back to positions. Fix at the produced construct; distrust name-keyed analysis
    downstream of binding rewrites.

12. **A box's `drop_fn` may free the box it runs on** (via a cycle dropping the last weak
    ref). Strong owners hold **one implicit weak reference**, taken in `lyra_rc_alloc` and
    dropped after the glue returns. Do not "simplify" to a `weak == 0` test — ASan-confirmed
    double free.

13. **A bound-dispatched call is resolved in two places; ask both.** The typechecker resolves
    abstractly and publishes one candidate per implementing type. Use `candidateKey` for the
    lookup (the table uses the typechecker's spelling, not module-prefixed
    `recordedType(...).String()`) and `methodParams` for borrow modes (the resolution table
    has no entry). A method reached *only* through a bound: `Specializations()` includes
    bound candidates, and `methodSignature` falls back to the trait's signature.
    - **Wrong-scope resolution disappears in a one-module program** — the backend suite
      prepends `module main` for that reason. **A pass checking a body outside
      `checkInModule` must install the module scope itself**; test it where the prelude is
      real.

14. **A diagnostic with no Location appears on every file** (`diagnosticsFor` keeps
    location-less diagnostics as program-level). Set a new node's span; check the node you
    report against has one.

15. **A diverging operand lowers to a nil, and every consumer must stop.** `panic` is
    `never` and fits anywhere; test with `diverged(v, block)`. llir accepts the nil and dies at
    `m.String()`. `coerceAggregateElem` rejects a nil with rule 5's loud error.

16. **A comment is a named node.** Comments are `extras` and can sit inside any list, so
    `IsNamed()` does not mean "element" — use `cst.IsComment` in every list collector.

17. **A builtin returning an owned managed value** must be named in
    `calleeIsOwningBuiltin` (the unresolved default treats a result as borrowed → leak) and
    lower **branchlessly** (a merge block defeats `flushStmtTemps`). `read_line` is the model;
    `<=>` is branchless for the same reason.
    - **The mirror on the argument side**: a builtin **taking** a managed value it does not
      keep must be named in `calleeIsBorrowingBuiltin`, beside `print`/`println`. There the
      unresolved default is *transfer* — leak-safe for an unknown callee, a leak for a shim
      that only reads what it was handed. Both defaults are wrong in the same direction for
      a builtin, and neither is reported by anything but LeakSanitizer on Linux
      (`dir_names(path)`, 09/17).

18. **A value-range fact is only as good as the pass's knowledge of every write — and the
    backend drops traps on it** (`res.RangeSafety` in `arrays.go`, `arithmetic.go`). A stale
    interval is a missing trap in safe code.
    - A name whose address is taken with `&mut` is never tracked in that function
      (`tracked`), flow-insensitively.
    - `resolveConstantInt` folds only a binding that cannot change (`!CanMutateInterior()`).
    - **Adding a way to write a binding**: the range pass must model it or untrack the name,
      and constant folding must not treat the binding as fixed.

19. **A warning carries its own code.** The uncoded reporters — the typechecker's
    `addError` (which attaches the generic `lyra-E001`) and the collector's `AddError` /
    `AddErrorRelated` (which attach none) — take only `SeverityError`; a warning goes
    through `addWarning(loc, code, …)` or `AddErrorCoded`. Otherwise it prints as
    `warning [lyra-E001]`. `TestCodes_UncodedReportersTakeOnlyErrors` (`pkg/diagnostic`)
    checks every call site statically, untested paths included.

## Feature implementation notes

Semantics are in `LANGUAGE.md`; these are the compiler-side traps.

**Documentation comments**
- `ast.Doc` (`pkg/ast/doc.go`): body, `Summary`, classified `Sections`. `NewDoc` returns nil
  for an empty comment.
- Docs attach to declarations: field docs are `TypeDeclStmt.MemberDocs` (`MemberDoc(name)`),
  never `types.StructField`. A new documentable declaration gets a Doc field on its AST node.
- Attachment is `ctx.DocFor(node)` (`collector_ctx/docs.go`); top-level stamping is
  `walkProgram`'s `attachDoc`. `DocFor` absorbs two CST quirks: an extra before a node's first
  token attaches to the enclosing node, and a separator (`|`) may sit between doc and node
  (`IncludingTheFirst` tests in `collector/tests/doc_comment_test.go`).
- `lyra-W017` is `ctx.ReportStrayDocs`, a post-pass; claims keyed by start byte, reset per
  file (`ctx.ResetDocs`).
- `collector/tests/prelude_docs_test.go` is the coverage guard (every prelude declaration
  documented, `# Panics` exactly on trapping functions). `lyrac check` exits 0 on W017.

**Operator dispatch**
- Comparisons are the compiler's: `Eq`/`Ord` found by `@builtin(Eq)`/`@builtin(Ord)`, with
  candidate impls filtered by resolved *declaration*. `(_==_)` is `lyra-E039`.
- Arithmetic/bitwise dispatch keys on the **method name**; inert operators warn `lyra-W015`.
- "Primitive" is the receiver **unstripped** (stripping first makes scalar newtypes
  operator-dead). Overflow builtins on a newtype are `lyra-E043`.
- Resolution is `resolveTraitMethodNamed`, shared with `.method()` calls. Purity charges
  operators via `operatorImplEffect`.

**`type` and `alias` — the internal names are the old ones**
- The source keywords are `type` (nominal, a *newtype*) and `alias` (transparent); until
  10/08 they were `newtype` and `type`. Everything inside keeps the old vocabulary: the CST
  nodes `constrained_type`/`type_alias`, `types.ConstrainedType`, `TypeDeclStmt.IsAlias`,
  `stripNewtype`, the `newtype` test files. Text a user reads — diagnostics, hover,
  `lyrac doc` signatures — says `type` and `alias`.
- **Old source with `type X = Y` still parses**, now as a nominal type: a silent change of
  meaning, not an error. Rewrite aliases to `alias` before (or with) `newtype` → `type`.

**`impl Type { … }` blocks** (`collector/inherent_impl.go`, `declarations/inherent_member.go`)
- Erased in the collector: `walkProgram` expands each member into its top-level
  `VarDeclStmt` with `self` typed. **No pass downstream may learn about the block**; a
  behaviour difference between a member and the hand-written method is a collector bug.
- The type reaches the member through `Ctx.InherentTarget`, taken (and cleared) at the top
  of `collectIdentifierDeclaration` — before the value, so a nested `let` is local, and
  before registration, since `DeclareOverload` keys on the receiver's type.
- **`Self` in a member is replaced as it is collected** (`Ctx.SelfIs`, held for the whole
  member, nested lambdas included): `parseType` answers the block's type, and a name written
  in an expression (`Self { … }`, `Self(x)`, `Self.f()`) goes through `Ctx.TypeNameText`. A new
  place reading a type name from expression text must ask it too.
- Refusals are `lyra-E089`; `collectStatementByKind` reaches the node only below the top
  level, and refuses it there.
- A member with no `self` is an **associated function**: the same declaration under
  `ast.AssociatedName` (`Dice.seeded`, which no source can spell), with
  `LambdaExpr.AssociatedTo` holding the type. `typechecker/associated.go` resolves `Type.name`
  from the type, never from that name: an alias or a second module may spell it differently.
- A block's `where` (`InherentTarget.Bounds`) is merged into each member's
  `GenericParams`, never only into `LambdaExpr.GenericBounds`: the list is what
  `pushGenericBounds` puts in scope. A member with no list is given its signature's.

**Supertraits**
- Obligation `lyra-E040` in `checkTraitImpl`. Use: `closeOverSupertraits`
  (`typechecker_trait_dispatch.go`), a transitive closure at the **two writers** of
  `tc.genericBounds` — `pushGenericBounds` and `checkTraitImpl`. A new reader is correct for
  free; a new writer must close too.
- Cycle-safe by a visited set (a DAG assumption hangs the editor). The backend needs nothing.
- A bodiless trait: `declarations/trait_decl.go` reads the body with `cst.Field` + nil check,
  not `MustField` (which would drop the trait → `unknown trait` at every impl).
- `std/prelude/math.lyra` ships `Add`/`Sub`/`Mul`/`Div`/`Arithmetic` impls for all numeric
  widths so bounds are satisfiable.

**Trait default methods**
- `Self` is `types.GenericType{"Self"}` bounded by the trait; checked once
  (`checkTraitDefaultMethods`), monomorphized per implementer via `SetBoundCandidates` and
  `Resolution.Bindings`. An applied `Self<a>` stays a `types.SelfType` (args are types, so
  `Self<i64>` is representable) and dispatches through Self's bound like the bare variable;
  `TypesEqual`/`isAssignable` compare its arguments. For a **holed** impl target
  (`Result<_, e>`) `Bindings["Self"]` is the pattern at the receiver's bindings
  (`Result<_, string>`), not the receiver: only the holes say which position `Self<a>`'s
  argument fills (`types.ApplySelf`).
- `publishCandidatesAt` substitutes each bound call's recorded receiver under the
  specialization's bindings before matching: inside a default a receiver may be `Self<bool>`
  after a `map`, whose candidate key is `Box<bool>`, not the enclosing `Box<i64>`.
- **`ast.TraitMethod.DefaultImpl()` is the one instance** — many caches key on its pointer.
- Dispatch tries the impl's clauses first, then the default.
- `publishDefaultBodyCandidates` publishes the body's inner bound calls at the concrete
  receiver.
- An unsatisfied bound in a default body advises a supertrait (`reportUnboundTypeParameter`);
  its test applies the advice and compiles.
- `checkOneDefaultMethod` → `moduleScopeOf` installs the module scope (rule 13). A generic
  call there records `callee<t=Self>`; `closeInstantiations` seeds from
  `MethodTable.Specializations()`.
- Deep-copying defaults into impls was rejected: no cloner exists, and a missed case is a
  silently shared subtree.

**`?`, `From` and receiver-less calls** (`typechecker_try.go`, `typechecker_functions.go`)
- `inferTryExpr` pushes `Result<want, E>`/`Maybe<want>` as the operand's context
  (`wrapInEnclosingReturnKind`). A mismatched error looks up `impl From<from> for to`
  (`fromConversion`, matched on the trait argument too) and records it on the `?` node
  (`MethodTable.SetTryConversion`); the backend calls it in `lowerTryPropagate`, the purity
  pass charges it in its `TryExpr` arm, and `Specializations()` includes it so the ownership
  table exists. `checkImplCoherence` keys on trait args, so `From<A>`/`From<B>` coexist.
- `inferTraitMethodPathCall` routes a method whose first parameter is not `Self` to
  `inferReturnDirectedTraitCall`: `Self` is solved from `currentExpectedType()` against the
  declared return, else from an argument. A variable `Self` is a bound call with the solved
  variable recorded (`SetBoundSelf`), which `lowerTraitPathCall` keys the candidate by.

**Raw pointers** (`typechecker_pointers.go`, `backend/llvm/pointers.go`)
- `lyra-E011` runs in `driver.go`; its unsafe-call half and `requireUnsafeBuiltin`
  (`p.offset(n)`, needs the receiver's type) are in the typechecker.
- `&mut` on a captured binding is `lyra-E024` via `checker/captured_assignment.go`.
- Mutability is two checks: `requireMutableRoot` (reuses `checkLValueAssignment`'s rule) and
  the pointer's `IsMut` in `checkDerefWrite`.
- **`UnsafeBlockExpr.Body` is a pointer** — by value, the scope table's key would be a copy.
- `^mut T` → `^T` is assignable (`isAssignable`); `TypesEqual` still distinguishes them.
- `offset` lowers to `getelementptr` on the pointee type.
- **`nullptr`**: `NullPtrExpr.GetType` is the `untyped_nullptr` placeholder (a
  `PrimitiveType` name, not a new type kind); the context pins it in `propagateExpected`, and
  the backend reads the TypeTable — clang 15's typed pointers make `i8* null` ≠ `i64* null`.
  `lyra-E069` is a sweep at the end of `checkRange` (`checkUnpinnedNullPtrs`). `lyra-E070` is
  in the collector.
- **Pointer `==` keys on the Lyra type** (`isRawPointerExpr`) — a `shared` aggregate is also
  an LLVM pointer and compares by value (`TestExec_SharedAggregateEquality`, `TestExec_NullPtr`).

**Lazy sequences** (`typechecker_yield.go`, `seqElementType`, `backend/llvm/seq_lower.go`,
`seq_coro.go`)
- `Seq<t>` is `typechecker.SeqTypeName`. A consumed producer is inlined at its consumer.
- `mentionsSeq` is the skip: such functions are never declared/specialized;
  `lowerFunctionCallExpr` inlines first. A `Seq` reaching `lowerType` is `errSeqNotLowered`.
- Every inlined body runs in a `seqEnv`; anything a body's lowering depends on beyond the
  shared frame/temp stacks belongs there (`pendingBase`).
- `emitReturn` honours `inlineRet`; nothing else may emit `ret`.
- A consumer's `loopCtx` carries the consumer's depths.
- A sequence *value* is a coroutine: a `shared` box with `lyra_seq_drop` glue and a
  `{ i1 has, t value }` promise via `llvm.coro.promise`. Bodies are emitted after everything
  else (`defineSeqCoroutines`). `yieldValueTo` picks inline vs suspend. Managed parameters
  are retained and framed. `CheckCoroutineSupport` gates clang < 15 — any new consumer of
  emitted IR must ask it.
- **Pass a drop function to the release shim as `i8*`**, never the `*ir.Func` (Linux
  typed-pointer error).

**`let … else` (`lyra-E074`)** — `checker.CheckLetElseDiverges`, after typechecking (reads
`never`). The backend check in `lowerElseDestructuring` stays (rule 5). `lowerIf` seals an
unreached merge with `unreachable`, as `matchMerge.value` does; if front and back end
disagree, the front end must stay the more permissive. `CheckUseAfterMove.letElse` and
`CheckMustRelease.letElse` rely on it (payload in the enclosing scope, else unreachable).

**Leading `-`/`(`/`[` (`lyra-W023`, `lyra-W024`)** — `checker.CheckLeadingMinusContinuation`.
Fires only when the previous statement is a discarded pure value (`discardedValue`, a short
list defaulting to silence). The negation is found on the **left spine**. A parenthesized
single expression is erased from the AST, so `(` is detected by **column** (statement span
starts one before its expression).

**`@must_release` (`lyra-W022`)** — `checker.CheckMustRelease`, `must_release_test.go`.
- The attribute argument is an `identifier`, resolved from the **type declaration's**
  location; discharge is matched against the resolved declaration, name as fallback. An
  unrecognized call shape never manufactures a warning.
- Branch join is **intersection** (use-after-move's is union).
- A call to a `@borrowed` function (`LambdaExpr.ReturnsBorrowed`, set by the collector's
  `collectDeclarationAttributes`) is tracked with `resource.borrowedFrom` set: `report` skips
  it, and `discharge` or a direct argument to its release function reports `lyra-W025`. It is
  marked in `resourceOf`, so every acquisition path sees it.
- Unwrapping: `match`/`if let`/destructuring share `arm` over an `unwrapper`; `let … else` is
  handled like a `VarDeclStmt`. `beginUnwrap` also treats an obligation-producing scrutinee
  expression. Each name a pattern binds takes the obligation of **its own type**
  (`tt.Binding`, `boundResources`), never its position; a name inside `w @ …` is a view of `w`.
- Views, not handovers: a named binding's unwrapped payload; field/element/deref reads
  (`isStoredPlaceRead`, looking through a one-expression `unsafe` block); `MemberExpr`/
  `IndexExpr`/`TupleIndexExpr` over a name. A temporary scrutinee's payload *is* the handle.
- **Escape is the default** — no list of construction kinds (rule 8).
- An under-reporting pass is silent when broken: keep must-fire tests (`assertLeaks`) and check
  against real programs using `bindings/raylib`.

**Constructors as function values** (`pkg/driver/constructor_value.go`) — a payload
constructor written bare (`xs.map(Width)`) is erased by the driver, before every pass, into
`(p0) => Width(p0)`, with `LambdaExpr.ConstructorValue` holding the node the program wrote.
- The parameters are blank: the context types them, and `fillConstructorLambda` (typechecker)
  fills what none did from the declaration, or refuses a generic one once (`lyra-E073`).
- **The invented parameters sit at the constructor's span**, the narrowest nodes there, so
  the editor must not see them: `ast.PatternsOf` reports none, and the server's expression
  walks (`walkProgramExprs`, semantic tokens) visit `ConstructorValue` instead of the lambda.
  A new LSP walk over raw `ast.WalkStmt` needs the same substitution.

**Array sizes named by a `const`** (`pkg/driver/const_array_size.go`) — `[MAX]u8` is
erased by the driver, before every pass, into `[8]u8`: the collector writes a named size as a
`const` generic parameter's `SizeVar`, and `foldConstArraySizes` replaces each that a module
`const` the writing module reaches answers (`reachableConst`, `constSize`), skipping a name an
enclosing binding declares `<const N>`. **It reaches every type by reflection** over the
program's exported fields (and `SymbolTable.Functions`, for an extern's `Func`), as
`pkg/printer` does — so a new node or type kind is covered with no case to add. A size it
leaves is `lyra-E031`'s, which asks the same `reachableConst` to say "a `const`, but not a
size".

**A size in `const` parameters is canonical text** (`pkg/types/size.go`) in `StaticArrayType.SizeVar` and `ArraySize.Var`: `N`, `N+1`, `2*N+M`. Read it with `SizeVarNames`, `SubstituteSize` and `SolveSize`, never as one name. The same driver pass settles `Ring<t, N>`'s bare `N` into an `ArraySize` and an impl's introduced parameters (`LambdaExpr.ImplConstParams`, `TraitImplStmt.ConstParams`). A read of `N` as a value is marked in the type table (`IsConstParam`); the backend lowers it from `typeSubst`.

**Builds in parts, cached** (`cmd/lyrac/objects.go`, `pkg/backend/llvm/parts.go`) — `lyrac
build`/`run` split the program (`EmitParts`), compile each part on its own core and keep its
object under the hash of its text; optimized builds link by ThinLTO. **A part's text must
depend only on what it holds**: a new symbol numbered program-wide (a counter in its name)
needs a stable name (`stableNames`, or `numberedGlue`) or every edit recompiles every part
naming it — `TestEmitParts_NoProgramWideNumbering` fails on one. A new module-level IR shape
(an internal function, a private variable, metadata) must be handled in `splittable`/
`assembleParts` or refused there, never passed through. **A function named after its place
in the source belongs to its module's parts** (`funcModule`): in the program's pool, spread
by a hash of the name, a line added above a file's closures renamed them all and changed
every pool part. Details: cmd/lyrac/README.md.

**An instantiation's symbol is kept once worked out** (`instantiationSymbol`,
`backend/llvm/type_identity.go`), keyed by `currentLoc`, `specSite` and the type spelled by
`symbolCacheText`, which refuses any shape it cannot spell whole (a type variable, a function
type). **Anything new the symbol comes to depend on goes into that key**, or one module's
`Color` is named as another's; `TestSymbolCacheText_KeepsApartWhatNamesApart` holds the spelling.

**Fixed point** (`pkg/types/fixed_point.go`, typechecker and backend `fixed_point.go`, `driver/fixed_impls.go`) — a format is a primitive named `fixed<8,8>`, so a primitive-keyed walk is right unless it asks by width (`LLVMPrimitive`, `IsSignedInt`, `primitiveLayout`). Arithmetic asks `types.AsFixed`. The expression head `fixed<8, 8>` is an identifier of that name, which `types.ConversionTargetName` takes for a conversion. `driver/fixed_impls.go` adds the prelude's trait impls for each format the collector saw, as a generated file of the prelude's module.

**Foreign functions** — see [`pkg/backend/FFI.md`](pkg/backend/FFI.md).

**Live reload (`lyrac run --live`)** — design `pkg/backend/LIVE.md`; backend
`pkg/backend/llvm/live.go`, CLI `cmd/lyrac/live.go`. Only `main` polls, and only `main`
and the thunks of functions used as values call through slots, so only `main`'s frame
outlives a swap. A generation N binds every global the running program holds — generation
0's and those an applied generation added — and initializes only the new ones. **Whether a change may be applied is lyrac's
decision, made before the program hears of it**, against generation 0 (not the previous
generation). A symbol the backend numbers program-wide must be listed in `liveNumbered`, or
`main`'s normalized IR changes with unrelated code and every save restarts. A new runtime
global holding state is bound to generation 0's automatically if it is mutable and not
private (`isLiveState`); one that must stay per generation must be private. **A program
learns it is live from `LYRA_LIVE_PID` naming its own process** (`llvm.LivePIDEnv`), never
`LYRA_LIVE`, which generation 0 unsets at start-up: a loop that can block (a ui window
waiting for input) must wake to reach `main`'s poll, or every save restarts after lyrac's
2 s. **`--live` builds at -O0** unless an `-O` is given — clang's -O2 was 24 s of each save.

**Naming: the two remainders** — `%` is the **truncated** remainder (sign of the dividend,
`rem`) and `%%` the **floored** one (sign of the divisor, `rem_floor`). The grammar rules,
the AST constants (`MathBinaryOpRem`/`MathBinaryOpRemFloor`) and the standard library
(`checked_rem`/`checked_rem_floor`) all use those two words the same way. They were
`mod`/`remainder` with the meanings swapped relative to C, Go and Rust until 09/17, when
`checked_rem` had to pick one: `%` won it because `/` truncates, so `checked_rem` is
`checked_div`'s partner and `a == (a / b) * b + (a % b)`.

**Naming: "generator", "clause"** — a `gen` function is a **generator function**; `x in xs`
inside a comprehension is a **comprehension clause**, always qualified, because a bare
*clause* is a multi-clause function's arm (`desugarClauses`, rule 11). "Generator" alone
named both until 09/17 and now names neither. The grammar node and `ast.Generator` keep
their name — a contract with the golden files and the editors' queries — so the convention
is about prose and diagnostics, which is where the confusion was.

**Sweeping for surfaces nothing reads** — to find AST fields no pass consumes, enumerate
exported `pkg/ast` fields and grep for readers **outside `pkg/ast`, `pkg/printer` (reads all
by reflection) and tests**. The AST is rarely where phantoms live; check effect tables
(`builtinEffects`), glue switches and grammar rules with no collector consumer.

**Module exports are per file** — a name overloaded only in a later file of a multi-file
module was already exported bare; `exportToGlobal` lets a set supersede a global binding
that is one of its members. The prelude branch discards duplicate-definition errors, so test
such changes on a user module.

## Package map

| Package | What it is | Depth |
|---|---|---|
| `pkg/parser` | CGO wrapper around tree-sitter; `Parse(source)` | — |
| `pkg/cst` | CST accessors | below |
| `pkg/ast` | AST nodes | below |
| `pkg/ast/symbols` | `SymbolTable` + `Scope` tree; per-module resolution | [README](pkg/ast/symbols/README.md) |
| `pkg/types` | `Type` and implementations; allocation flavors | [README](pkg/types/README.md) |
| `pkg/typetable` | expression → type; method/instantiation tables | below |
| `pkg/analyzer/collector` | CST → `*ast.Program` + `*SymbolTable` | [README](pkg/analyzer/collector/README.md) |
| `pkg/analyzer/checker` | Standalone passes — purity, effects, use-after-move, value ranges | [README](pkg/analyzer/checker/README.md) |
| `pkg/analyzer/typechecker` | Inference, checking, generics, trait dispatch | [README](pkg/analyzer/typechecker/README.md) |
| `pkg/analyzer/captures` | Lambda free variables | [README](pkg/analyzer/captures/README.md) |
| `pkg/analyzer/ownership` | Retain/release placement; Perceus | [README](pkg/analyzer/ownership/README.md) |
| `pkg/modules` | Import resolution, namespacing, implicit prelude | [README](pkg/modules/README.md) |
| `pkg/target` | What a program is compiled for: `lyra.toml` lookup, the target table (`host`, `genesis`, `sms`, `gg`), and the platforms a `host` program builds for (`--target`) | below |
| `pkg/rom` | A small ELF linker for 68000 objects, and the Genesis cartridge layout and header | below |
| `pkg/driver` | The reusable front-end pipeline | below |
| `pkg/abi` | C calling conventions per target | below |
| `pkg/backend` | `Backend` interface; FFI notes | [FFI.md](pkg/backend/FFI.md) |
| `pkg/backend/llvm` | LLVM IR backend | [README](pkg/backend/llvm/README.md) |
| `pkg/docgen` | AST → per-module docs; Markdown renderer | below |
| `pkg/printer` | Reflection AST printer for golden tests | below |
| `cmd/lyra-lsp` | LSP server | [README](cmd/lyra-lsp/README.md) |
| `cmd/lyrac` | CLI: `check`/`build`/`run`/`doc` | [README](cmd/lyrac/README.md) |
| `bindings/` | Per-library FFI binding modules (SDL3, SDL3_image, raylib, jpeg, webp, HarfBuzz, FreeType, tree-sitter, `menubar` with its own Objective-C shim, `pty` with a C one, `wake` (a thread waking an SDL wait for a file descriptor's data, a C shim), `hittest` (SDL's hit test answered from a drawn title bar's areas, a C shim), `dialog` (SDL's open and save dialogs, their answers queued and the wait woken, a C shim), `worker` (`ui`'s files read and written on a thread of their own, in order, their answers queued and the wait woken, a C shim), `accesskit` over AccessKit's pinned, downloaded prebuilt release with an Objective-C shim, `gpu` (`ui.gpu`'s renderer over SDL_GPU, Metal or Vulkan, a C shim; its shaders one GLSL source compiled to SPIR-V and MSL by `tools/shaders.sh` into a committed `shaders.h`), `gpu3d` (meshes drawn lit over SDL_GPU with the raylib glTF viewer's lighting, one mesh as many instances in a draw, an HDR environment's or a file's own (`EXT_lights_image_based`), emission past white blooming, a C shim, its shaders compiled the same way; `model.lyra` puts a `std.gltf` model through it, for `examples/gpu3d/viewer.lyra`), `draco` (Google's Draco for glTF's `KHR_draco_mesh_compression`, a C++ shim built as a *shared* library, `liblyra-draco`, carrying the C++ runtime; a stub archive without Draco), and Dear ImGui over a downloaded, pinned C++ half — with `bindings.imgui.ui` over it, an interface as a tree of nodes, components and scoped style sheets, and `.lui` markup generated into it by `tools/lui`) | [README](bindings/README.md) |
| `ui/` | The GUI framework (Lyra): the display list (`ui.draw`), its tessellation (`ui.tess`), colour as CSS Color 4 writes it with Oklab, OKLCH and HSV (`ui.color`), the `Platform`/`Renderer` seams (`ui.backend`) and their SDL3 implementation (`ui.sdl3`); text (`ui.text`, HarfBuzz shaping and a FreeType glyph atlas), styles and the cascade, states as CSS's pseudo-classes (`ui.style`), a constraints layout of `Node<e>` painted as a display list (an element the program paints among them, `painted`; a `popup` floating from an anchor, placed within the window after the layout; a `modal` dialog over a scrim, the only thing taking input while open; tooltips by the pointer once it rests; a number field, radio buttons, a disclosure, a section (a panel's group of controls under a title, set apart by a shade and an edge), a progress bar, separators, a splitter and a table (`forms.lyra`, `table.lyra`); docking, panels in tab groups split and rearranged by dragging tabs, the arrangement the program's (`dock.lyra`), a tab carried to another window's dock or torn off into a window of its own; menus drawn and in the Mac's own bar; a tab bar; a title bar the program draws, with the window's own buttons; a swatch opening a colour picker), with CSS's flexbox and grid beside Flutter-style rows and columns and `@media` rules keyed into the layout cache by what they answered, and CSS's `overflow` with overlay scrollbars on any element and the window (`ui.layout`, a directory module), input routed to the program's events with the framework's state by identity (`ui.interact`), CSS's transitions — paint-only properties blended after layout, sizes through the next one (`ui.motion`), the accessibility tree VoiceOver hears through `bindings.accesskit` (`ui.access`), the run loop with commands, subscriptions and a `Host` `main` can step for `lyrac run --live` (`ui.app`) — several windows, the ones beside the main one the program's data (`App.windows`), each with a `Ui` of its own, every `Platform` call about one naming its `WindowId` — the GPU renderer, one device claiming every window, with shadows, gradients and blur and its fallback (`ui.gpu`), and scripted input on a clock of its own (`ui.script`). `tools/lui` writes markup for it (`<script target="ui">`). A root beside `std` and `bindings`, linked by `build.sh` | [README](ui/README.md) |

**`pkg/cst`** — `cst.Field(node, "name")` is *the* way to read a grammar field (same nil
semantics as `ChildByFieldName`, rule 2, but caches the field id — a large per-keystroke win).
Benchmark with `pkg/driver`'s `BenchmarkAnalyze_*`.

**`pkg/ast`** — `AstNode` (`GetLocation()`), `Named`, and `Statement`/`Expression`/`Pattern`.
Nodes embed `AstBase` with a 1-based `Location`. Files by kind (`expr_math.go`,
`stmt_loop.go`, `decl_trait.go`). The pattern rules every pass shares live here:
`WalkPattern`/`EachPatternBinding` (walk_pattern.go) and `MatchPositions` (which element of a
tuple or payload pattern matches which position, `...rest` included).

**`pkg/typetable`**
- `TypeTable`: `Set`/`Get`. `SetCallee`/`Callee` (`calleetable.go`) records only
  receiver-overloaded calls — read it first, then fall back.
- `MethodTable`: call → `*ast.TraitMethodImpl`; nil-receiver-safe `Get`. `SetBound`/`GetBound`
  record abstract bound dispatch (`BoundMethodRef`); purity joins over all impls.
- `SetBuiltinMethod(call, allocates)`: read by purity's body walk.
- `SetBoundCandidates`: one resolution per implementing type; the backend picks by
  substituted receiver. **Impl matching stays in the typechecker.** Unsatisfied bound is
  `lyra-E036` at the instantiation.
- `Resolution.SpecKey()` names a specialization (symbol, method cache, ownership table).

**`pkg/driver`** — `driver.Analyze(source)` / `AnalyzeUnits(units)`: parse → collect →
`checker.Check*` → `typechecker.Check` → `captures.Analyze` → `checker.CheckPurity` →
`checker.CheckTarget` → `ownership.Analyze`, returning `Result{Program, SymbolTable,
ScopeTable, TypeTable, MethodTable, Ownership, Captures, RangeSafety, Target, Diagnostics}`
with all errors as `[]diagnostic.Diagnostic` (CST positions converted to 1-based).
`HasErrors()`/`Errors()`.
- **The target comes from the entry unit's file** (`target.ForFile`, the nearest `lyra.toml`
  above it), so `lyrac` and the LSP need no flag and cannot disagree. Units whose module path
  starts `std.`/`bindings.` are not checked against it (LANGUAGE.md § Targets).
- A check whose answer depends on the *settled* type (after propagation) reads the TypeTable
  post-typecheck and lives here (e.g. `CheckArrayRepeatAliasing`, `lyra-W019`).
- **The generic instantiation set is closed before per-specialization ownership runs**
  (`instantiations.go`); otherwise composed specializations get the generic ownership table
  and a `t = string` body emits no retains/releases.
- **An instantiation carries its request site**: lowering enters the generic's module, but
  type arguments resolve from the site — `lookupNamedType` falls back to the site's key after
  the current module's. Composed specializations take the outer site.
- **Syntax errors are reported by the driver, not the parser** (`syntax_errors.go`):
  unbalanced delimiters are matched over the CST's tokens (MISSING ones skipped) and named
  at the opener, replacing tree-sitter's ERROR/MISSING reports past the first; then every
  later error inside a top-level item holding a syntax error, and every warning in that
  file, is held back. A new opening token in the grammar belongs in `closerOf`. A `ref`/`mut`/`own`
  where no type takes one is one of these, told apart by the shapes recovery leaves and given
  `lyra-E093`'s message (`mode_outside_parameter.go`); a return type's parses, and the collector
  refuses it.
- `driver.ResolveEntryPoint(res)` (`entrypoint.go`): top-level `let main`, zero parameters,
  returning `u8` or void. Build-time only, not part of `Analyze`.

**`pkg/backend`** — `backend.Backend{Name(); Emit(res, entry)}`, called only on error-free
analysis. **The backend is told its platform, never asks the machine**
(`llvm.NewForPlatform(p)`: the extern ABI from `p.Triple`, and `p.OS`/`p.Arch`): its only OS
facts — `TIOCGWINSZ` (`tui.go`), `struct dirent`'s name offset and `readdir`'s symbol
(`dirent.go`) — are keyed by the platform, so a program built here for the iOS Simulator or
Linux takes that platform's. **No `runtime.GOOS` in `pkg/backend`**
(`TestBackend_AsksTheMachineNothing`); an unmeasured platform is refused, not guessed.
`llvm.New()` is the machine's platform (`target.Machine()`).

**`pkg/target`** — `target.ForFile(entry)`: the nearest `lyra.toml` above the entry file,
strictly parsed (`target = "…"` and comments; anything else is `lyra-E086`), and the target
table (`host`, `genesis`, `sms`, `gg`: host, heap, CPU, emulated types). The driver records it on
`Result.Target`; `checker.CheckTarget` and `lyrac build` read it. **A `host` program is built
for a `Platform`** (`platform.go`) — `macos-*`, `ios`, `ios-simulator`, `linux-*`: its triple,
OS, processor, Apple SDK, linker (the machine's C compiler; Xcode's clang with the SDK; `zig
cc`) and runner (here; `simctl spawn`; Docker). `--target` names one (`PlatformNamed`), else
`Machine()` — **the one place `runtime.GOOS` is asked**. **The machine's own row is built and
run as the machine** (`asMachine`, by either way in): the Linux rows link with zig and run in
Docker from a Mac, but on that Linux with its own compiler, in place. Every platform is LP64.

**`cmd/lyrac`'s builds for another platform** (`platform.go`) are two steps: clang
`--target=<triple> [-isysroot <sdk>] -c prog.ll`, then the platform's linker; the machine's
build stays one step. **The triple rides the command line, never the IR**: clang normalises
a module's triple (`ios17.0` → `ios17.0.0`) and warns at every difference. A cross build's
libraries are `<root>/lib/<platform>/`, and a `pkg:` is the platform's own `.pc` file there
(`platformPkgFlags`: `--static --libs`, frameworks and all), never the machine's.
**`tools/sdl3-ios.sh`** builds SDL3 for iOS and the Simulator into `build/lib/ios*/`: a
pinned, SHA-checked release, static, without HIDAPI (whose CoreBluetooth would need a usage
string in every app). **`tools/sdl3-linux.sh`** builds SDL3 for Linux into
`build/lib/linux-*/` from a Mac, in a Debian 12 container (glibc 2.36, what `zig cc` links
against): static, its desktop back ends `dlopen`ed at run time, its arm64 atomics inline
(GCC's outline ones are libgcc's, which zig lacks); `build.sh` then builds `bindings.audio`
there with `zig cc` and `zig ar` (the Mac's `ar` gives ELF objects no symbol table). **A Linux
program runs in Docker as if here** (`dockerCommand`): the program's directory, the working
directory and the temporary directory mounted at their own paths, `SDL_*`/`LYRA_*`/`TZ`
passed in, and the container named so a stopped run ends it (`stopApp`) — so
`SDL_VIDEO_DRIVER=dummy … --ppm $TMPDIR/f.ppm` plays a game headless, as Vega's Run on Linux
does. **An iOS program over SDL3 is an app** (`app.go`): SDL starts on iOS
only inside UIKit's application, so the backend emits the entry as `lyra_main`
(`Backend.EntrySymbol`) and `runtime/ios/main.c`'s `main` hands it to `SDL_RunApp`, exiting
with its status; lyrac writes `<name>.app` (program, `Info.plist` with `UILaunchScreen` —
without it iOS runs the app below the screen's resolution — signed ad hoc) and `run` installs
it and runs `simctl launch --console-pty`. **`simctl` answers 0 whatever the app did**, so the
start-up's last line is `lyra-exit: N`, which `appOutput` strips and exits with. A program
without SDL3 stays a command-line one (`simctl spawn`). **A device's app** (`device.go`) is
signed with the provisioning profile covering its identifier (exact before a wildcard
`TEAM.*`, `$LYRA_IOS_PROFILE` first) and the keychain identity whose certificate it carries,
the profile embedded; `run` installs and launches it with `devicectl`. **The app is not lyrac's
child**: an interrupt or SIGTERM reaches only the launcher, so lyrac terminates the app itself
(`stopApp`) — Vega stops an iOS Run by killing its `lyrac run`. `LYRA_TEST_TARGET=<platform>`
runs `pkg/backend/llvm`'s behavioural suite there (`platform_harness_test.go`: every test
binary through `command(bin, …)`, a Linux one in a container sharing the temp and cache
directories at their own paths; the sanitizer tests skip).

**`pkg/rom`** — `rom.Link(required, library, layout)`: relocatable ELF32 68000 objects to a
flat image — vectors at 0, code and constants from `CodeStart`, `.data` running in RAM with
its copy in ROM at the same offset from `__data_load` as from `__data_start` (they drifted by
two bytes when aligned separately), `.bss` after it; relocation types 1–6; a library object
linked only when it defines something needed. `GenesisCartridge` pads to 128 KB banks and
writes the header and checksum; `ExplainUndefined` turns a missing `malloc` into a sentence.
Tested against checked-in objects (`testdata/*.o`, rebuilt by `testdata/make.sh`).

**`pkg/abi`** — `Classify(target, aggregate, isReturn)` for AAPCS64 and SysV AMD64.
`abi_diff_test.go` checks against clang (19 shapes × 5 targets). AAPCS64 register-passes an
HFA of any size and has asymmetric param/return widths; SysV can change arity, so
classification reaches call lowering. `FromTriple` (lyrac, from the platform) /
`DetectTarget(cc)` / `HostTarget()`. iOS and the Simulator are rows of the diff test. **Windows is
`Unknown`** — refused at the crossing, never guessed.

**`pkg/docgen`** — `Collect(res, opts) []Module` + `RenderMarkdown(m)`; the model knows nothing
of Markdown.
- Pages group by receiver (`pageSections`, `Module.Partition`): types/traits, impls, free
  functions, `## Functions on \`T\`` (associated) and `## Methods on \`T\``, values. Group on `types.HeadName`, display `typeName`
  (not the same string); borrow modifiers are not part of a group.
- **Signatures are re-rendered from the AST in source syntax** — never sliced from source or
  via `Type.GetName()`. Member names use `ast.MethodName.Key()`. Guard:
  `TestSignature_RoundTripsThroughTheParser` (covers `Decl.Signature`; trait `Members` need
  their own).
- Doc bodies are heading-shifted before embedding; `ast.ShiftHeadings` and
  `ast.TagBareFences` share `ast.walkDocLines`, the single fence tracker.

**`pkg/printer`** — `printer.PrintAST(program)` (omits zero/nil/empty);
`printer.NewPrinter().Print(node)` dumps a CST node.

## Building

```bash
./build.sh          # build/{lyrac,lyra-lsp}, with std -> ../std, bindings -> ../bindings, ui -> ../ui
```

- `lyrac` finds the standard library beside its executable, or at `LYRA_STD`.
- **The root is the directory containing `std/`** (rule 7); returning `std/` itself silently
  finds no prelude.
- **`build/std` is a symlink** — a copy drifts from edited prelude sources.
- `stdRoot` resolves symlinks before taking the executable's directory (`os.Executable`
  differs between Linux and macOS).
- `build/` is gitignored as a directory. Point VS Code's `lyra.languageServerPath` at
  `build/lyra-lsp`.
- **`build/runtime` is a symlink too**: `runtime/genesis/runtime.c` (vectors, start-up, the
  interrupt entries — the vertical blank's handler run with the horizontal interrupt let in,
  LANGUAGE.md § Targets — the memory functions — `memchr` too, for `cstring_ptr`'s NUL check, its length C's 32-bit `size_t` (`cSizeType`) — the panic screen) is compiled by `lyrac build` for a Genesis program with
  the M68k LLVM from `tools/llvm-m68k.sh`, cached in the user cache directory
  (`lyra-genesis/`), and linked by `pkg/rom` with the program and compiler-rt's helpers —
  or read from a **bundle** (`lyrac m68k-bundle OUT`, `m68k_bundle.go`: `bin/opt`, `bin/llc`
  and those objects precompiled, no clang; what a release carries beside lyrac as `m68k/`,
  refused when made from another `runtime.c`; looked for after `$LYRA_M68K_LLVM` and
  `~/Dev/llvm-m68k`, so a developer's full build wins over a stale one).
  **On the 68000 every aggregate moves through memory** (`lowerer.inMemory`, `sret.go`):
  returned through an `sret` slot and passed as a pointer to a copy, however small. The M68k
  LLVM's own demotion of a return too big for registers puts the hidden pointer in `a0` at
  the call and reads it from `d0` in a `fastcc` callee, and a function stops being inlined
  the moment it has a second caller (COMPLETED.md 10/15). **The runtime's `memcpy` and
  `memset` move longs** where both ends are even — a byte at a time, a cleared buffer cost a
  third of a frame. **Its 32-bit division and 64-bit multiply are its own** (`divu`, `mulu`;
  `__mulsi3` beside them), not compiler-rt's C, which took thousands of cycles each — a
  song's player spent a quarter of a frame in them (10/15);
  `TestGenesis_ArithmeticHelpersAgreeWithTheHost` holds them to the host's answers.
  **The M68k LLVM is patched** (`tools/llvm-m68k-patches/*.patch`, applied by
  `tools/llvm-m68k.sh` on top of its pin): an index beside a stack object was dropped
  from the address, so `xs[i]` on the stack read `xs[0]` (`TestGenesis_AVariableIndex…`);
  and a checked multiply was the 68020's `muls.l` (i32, a fault on the 68000) or never
  overflowed (i8/i16) (`TestGenesis_CheckedMultipliesRunOnThe68000`); and a 16→32-bit
  extension into an address register was `and.l #65535, %aN`, no instruction at all
  (`TestGenesis_NoExtendIntoAnAddressRegister`, IR cut by `llvm-reduce`); and a `fastcc`
  function returning a struct popped its hidden pointer, passed in A0, off the stack, so each
  call left the stack pointer a word higher, into its caller's locals
  (`TestGenesis_ARegisterStructReturnIsNotPopped`); and an `i32` multiply was always a
  call to `__mulsi3`, where the 68000's `muls.w`/`mulu.w` (16 × 16 → 32) do it in one or
  two — now one word multiply where both operands fit a word, shifts and adds for a
  constant of at most three bits, two for one word operand (an element's size), and the
  call only for the rest (0005, `TestGenesis_MultipliesOfEveryShapeAgreeWithTheHost`);
  and a branch past 16 bits, which the 68000 has no form for, stopped llc ("Cannot relax the
  instruction") — now a `jmp` to the absolute address, a `b<cc>` the opposite condition over
  one (0006, `TestGenesis_ABranchFurtherThanAWordReaches`), so a function may pass 32 KB.
  **0007–0011 make its code cheaper**, changing nothing a program does: a spill as a MOVE
  where the flags are dead, not MOVEM; an overflow check through the i1's mask one `bvs`;
  ADDQ/SUBQ (and LEA for an address register) made after register allocation of an ADD or
  SUB of 1 to 8, which the target never selected; a compare a CMP, not x86's SUB that
  copied the register; and a copy between a compare and its branch MOVEA or EXG, not
  wrapped in MOVE from SR and to CCR (0012 regenerates the LLVM tests they change); 0013
  makes a compare with zero TST, never made before, and 0014 moves a copy whose source
  lives on ahead of the instruction setting the flags (0015 their tests); 0016 branches on
  a boolean's bit rather than sign-extending it first; 0017 keeps a spill's memory operand;
  0018 makes post-increment, `(An)+` — a copy `move.w (%a1)+, (%a0)+` — with an M68k TTI asking
  loop strength reduction for it where every stream a loop steps through can be one; 0019 adds a
  constant to a pointer in its address register (LEA) rather than through a data register; 0020
  spills a byte register with a byte MOVE; 0021 makes an any-extension no instruction and a zero
  extension into another register or from memory `moveq #0` and the narrow move. 0022 moves
  a spill or reload where the flags are live ahead of what set them, as a MOVE. **A
  backend change moves every game's timing**: run Vega's `--check`, which plays scripted
  games frame by frame, not lyrac's tests alone.
  **The runtime's `__muldi3` takes a sign-extended pair as a signed 32 × 32** — what LLVM
  makes of a checked `i32` multiply, Lyra's `*`: one `muls` for two words. **llc writes
  objects without assembling text**, so an instruction the 68000 lacks reaches the ROM
  silently: when a Genesis program misbehaves, compare llc `-O0` with `-O2`, then toggle
  its passes (`-disable-machine-licm`, `-regalloc=fast`) before suspecting Lyra. **A Genesis test
  checks the backdrop too**: the runtime's panic screen is red, and a test reading only
  where a sprite stopped passes on a program that faulted where it stopped.
  Every Genesis object goes through `llc -code-model=medium -relocation-model=static`: the
  default small model stores through a PC-relative destination, which no 68000 accepts.
  The runtime's interrupt entries are naked C with inline `movem`/`rte`, and its weak
  `__lyra_interrupt_vblank`/`_hblank` yield to a program's `@interrupt` functions (the
  backend exports them under those names; `pkg/rom` lets a strong definition replace a weak
  one). Not LLVM's M68k interrupt convention (`cc 101`): it returns with `rte` but does not
  save the scratch registers it or its callees clobber. And LLVM's M68k assembler reads
  `move.w #…, %sr` as a move to d0, so the runtime writes that instruction as `.short`s.
- **`build.sh` builds `build/lib/liblyra-menubar.a`**, `bindings.menubar`'s C half (the
  AppKit shim on macOS, a do-nothing stub elsewhere). `lyrac` passes `-L<root>/lib`
  (`installLibDir`), so a binding with a shim links with no `LIBRARY_PATH` — and, for a
  shared library there (an install that ships one, as Vega's release does SDL3 on macOS),
  `-Wl,-rpath` to it, so the program runs against it. **And
  `build/lib/liblyra-pty.a`**, `bindings.pty`'s (`pty.c`, plain POSIX), **and
  `build/lib/liblyra-wake.a`**, `bindings.wake`'s (`wake.c`, POSIX threads, and the quit signals' handler
  waking an idle wait; every `ui.sdl3` program links it, and `cmd/lyrac`'s harness compiles it when `build/lib` lacks it), **and
  `build/lib/liblyra-hittest.a`**, **`build/lib/liblyra-dialog.a`** and
  **`build/lib/liblyra-worker.a`**, `bindings.hittest`'s, `bindings.dialog`'s and
  `bindings.worker`'s (`hittest.c`, `dialog.c`, `worker.c`, likewise linked by every `ui.sdl3`
  program and compiled by the harness). The harness gives `liblyra-menubar.a` its
  stub where `build/lib` lacks it too: `ui.sdl3` installs `App.menus` through it.
- **`build.sh` builds `build/lui`** (`tools/lui/lui.lyra`, std only): the `.lui` markup
  generator for `bindings.imgui.ui` and, by a script's `target="ui"`, for `ui`
  (bindings/README.md). Its output is ignored by
  lyrafmt and held current by `cmd/lyrac/lui_test.go`. Beside `lyra-lsp`, it is what the
  server runs to diagnose a `.lui` buffer (`cmd/lyra-lsp/markup.go`), as it runs lyrafmt.
- **`build.sh` builds `build/lib/liblyra-imgui.a`** when it can (`bindings/imgui/build.sh`):
  it downloads a pinned, SHA-256-checked ImGui, dear_bindings and FreeType into
  `build/deps/` (not vendored; FreeType compiled into the archive, for `set_font_hinting`),
  needs SDL3, and skips with a note when offline or without it. **And
  `build/lib/liblyra-accesskit.a`** (`bindings/accesskit/build.sh`): AccessKit's pinned,
  SHA-256-checked prebuilt macOS library merged with its shim; a do-nothing stub off macOS,
  offline or without SDL3. **And `build/lib/liblyra-gpu.a`** (`bindings/gpu/build.sh`): `ui.gpu`'s
  renderer over SDL_GPU wherever SDL3 is, a stub without it (whose `create` answers `None`), and
  `build/lib/liblyra-gpu3d.a` (`bindings/gpu3d/build.sh`) beside it, the same way. **And
  `build/lib/liblyra-draco.dylib`/`.so`** (`bindings/draco/build.sh`), shared since libdraco is
  C++; without Draco a stub `liblyra-draco.a` (the script removes the other kind first, as the
  linker prefers a shared library).
  **Their shaders are compiled ahead, not at build time**: each `bindings/*/shaders/` (Vulkan
  GLSL) becomes the committed `shaders.h` beside it (SPIR-V and MSL) only by
  **`tools/shaders.sh`** (not run by `build.sh`; its pinned toolchain into
  `build/deps/shaders/`) — **run it after changing a shader**, or `TestShaders_HeaderIsCurrent`
  fails for that binding (bindings/README.md § `bindings/gpu/`).
- **`tools/llvm-z80.sh`** (not run by `build.sh`) builds our own LLVM Z80 target, `tools/llvm-z80/Z80`, in `~/Dev/llvm-z80`: what `lyrac build` uses for `target = "sms"` or `"gg"` (`cmd/lyrac/z80.go`, `llvm.NewForZ80`), linked by `pkg/rom/z80.go` with `runtime/sms/runtime.ll`, which goes through llc alone. `tools/llvm-z80/README.md` has its conventions and what is missing, `tools/llvm-z80/test/run.py` and `fuzz.py` test it on Sheliak's Z80 core against the host compiler, and `go test ./cmd/lyrac -run SMS` runs Lyra programs on `smscheck`. **Every runtime helper needs a test**: LLVM's libcall signatures are not C's (`memset` takes an `i8`).
- **`tools/sdl3-ios.sh`** and **`tools/sdl3-linux.sh`** (not run by `build.sh`, as
  `llvm-m68k.sh` is not) build SDL3 for `--target ios|ios-simulator` and
  `linux-arm64|linux-x86_64` into `build/lib/<platform>/`; `build.sh` builds
  `liblyra-audio.a` into each one there.
- **`build.sh` also builds `lyrafmt`** when a C compiler, `libtree-sitter` and the sibling
  `tree-sitter-lyra` checkout are present, and skips it with a note otherwise. It lands
  beside `lyra-lsp`, which is where the server looks for it (`cmd/lyra-lsp/formatting.go`)
  — so `Format Document` works in both editors without either extension knowing about it.
- `std/prelude/` is one module across several files (constraints in
  `std/prelude/README.md`). Also: `std/collections/`, `std/ecs.lyra` (entities and
  sparse-set component stores, joins as `gen` sequences; `ecs_test.go` against a model), `std/json.lyra`, `std/math/` (with
  `linear.lyra`: `Vec3`, `Quat`, `Mat4` — column-major, `a * b` applying `b` first —
  `look_at`, `perspective` with depth 0–1), `std/gltf/` (glTF and GLB read into a `Model` of
  plain arrays, its cameras among them, `read.lyra`; posed, skinned and bounded on the CPU, `pose.lyra`;
  `cmd/lyrac/gltf_test.go` builds its files byte by byte), `std/obj.lyra` (OBJ and MTL into the
  same `Model`, `obj_test.go`),
  `std/unicode/` (grapheme clusters, UAX #29's extended ones: a generated table of runs of
  one class, `grapheme_table.lyra`, written by `tools/unicode/gen.lyra` from the character
  database `tools/unicode/unicode.sh` downloads, pinned — a new Unicode version is a run of
  it and the version's `GraphemeBreakTest.txt` in `cmd/lyrac/testdata/unicode/`, every case
  of which `unicode_test.go` holds it to),
  `std/tui/`, `std/temporal/`, `std/genesis/` (the console's vdp — which keeps a copy of CRAM, `color_of`, and turns on shadow and highlight, `shadow_highlight`, palette 3's colours 14 and 15 its operators (`genesis_shadow_test.go`) — **raster** — colours changed partway down the picture by the horizontal interrupt, its handler the module's own (`@interrupt(hblank)` in std, which the host refusal skips), the line read from the H/V counter and the colour's one word written in the gap between two lines (`raster.start`, `Raster`; every colour sent again each vertical blank, and fades followed through `vdp.set_fade`; `genesis_raster_test.go`) — and **kept to the world** (`raster.WORLD` in a row's colour, its line the map's; `raster.scroll_world(camera_y)` each frame): a frame's changes are **a plan**, three double-buffered as one asked, one shown, one built — `scroll_world` builds one in the game's loop into the plan neither shown nor asked for (two plans and an ask of none while building had the vertical blank land mid-build every frame, and none was ever shown), the vertical blank takes it up (`vdp.ask_raster_plan`, `send_colors`) with the colours changes above the screen give its top (`set_raster_top`), and the vertical scroll waits for the blank too, so the plane and the waterline move on the same frame; **the interrupt's step stays fixed** (`every`, Vega's 8 beside such changes) and a change between two is made by the one before it, which waits — the frame's first at its top line (`vdp.hblank_from_top`: the blank sets register 10 to 0, the first interrupt the step), so one is exact from line 3 down, one due on 1 or 2 coming at 3; a newly asked plan's first two changes are worked out as it is built (`prepare_first`) and copied at the frame's first interrupt (`take_first`); the next frame's first change is made ready as the last is made, so a frame's first interrupt only compares (`asked_since`), and what follows the timed write is a `@noinline` function of its own (`the_rest`): a heavier handler's way in had a frame's first colour pixels late (`TestGenesis_RasterKeptToTheWorld`, `…MovesWithThePlane`). **the change after it is made ready with it** (`second_*`), its port pointed and its word read, and written by `the_rest` at its line — worked out there, the second of two consecutive lines came a line late (`TestGenesis_RasterConsecutiveLinesAtOneInterrupt`), and called after its write, a third came pixels into its line; **`the_rest` reads each later change's line, wait and address command as `build_plan` worked them out** (`worked_out`: `plan_made`, `plan_until`, `plan_command`), so a run of changes on consecutive lines is a line apiece, every one on its line (`TestGenesis_RasterRunOfConsecutiveLines`; worked out in the loop, each took more than a line). **On the modern runtime the same changes are `std.game.raster`'s**: no interrupt and no palette, so a change is a colour of a palette's art replaced by another from a line down (`Raster { line, palette, from, to, world }`), `screen` drawing in bands of lines (`raster.bands`), each band's planes by its rows and its sprites clipped (`clip_lines`, in the renderer's scaled coordinates, set again at each sprite's scale), from the art recoloured for its set of changes — made the first time a frame shows it from the art's pixels kept at load (`tile_pixels`, `sprite_pixels`), the sprite sheet's areas by palette (`raster.use_sprite_areas`), kept **a part at a time** — a palette's tiles, or the sprite sheet, each by the replacements it takes (`tinted`): kept by whole sets, a stepping sky's bands times a cycle's steps overran the cache and remade the art every frame — at most `MAX_TINTS`; drawn from by index (`band_tiles`, `band_sheet`), as a texture held in a local is one `@must_release` asks to release (`TestRun_GameRasterChangesAColourBelowALine`). A second on the same line may land after the line has begun: one colour a line is what is exact. Up to 16 colours (`MAX_TOPS`) are given the top by changes above the screen — and **splits**, a plane's vertical scroll changed at a line (`raster.SPLIT_A`/`SPLIT_B` rows, `raster.scroll_split`, taken up by `vdp.set_scroll` with the plane's own so a vertical blank never sends one without the other; the vertical scroll then sent only in the vertical blank, `vdp.send_scroll_each_frame`): **written the line before, as soon as the interrupt comes** — the VDP takes a line's vertical scroll as the line two before it ends — and the address command one long and the word read through a pointer, so the colours' path tests nothing (a test there cost them the gap) (`genesis_split_test.go`, and Vega's `examples/split-test`; `std.game`'s `planes.set_split`, the plane drawn in two parts, `TestRun_GameSplitScrollsAPlaneApartBelowALine`) — **palette** — colour cycles turned a place a step (`Cycle`, `step_cycles`) and fades to a colour and back that wait (`fade_to`, `fade_back`) or are stepped a frame at a time as a cutscene's are (`start_fade_to`, `start_fade_back`, `step_fade`; the waiting ones are the stepped ones waited out) (`genesis_palette_test.go`; `std.game.palette` fades the modern screen by a colour drawn over it, `screen.set_fade`, `game_palette_test.go`, and turns its colour cycles as colours of the art replaced — `step_cycles` given the cycles' colours, which the art has no palette to hold, handing `std.game.raster` the replacements every band starts from, `TestRun_GameColourCyclesTurnTheArt`) — **pad**, pads 1 and 2, a 6-button pad's X, Y, Z and Mode read through its four TH rises where it answers the signature, so one read takes either pad — **save**, a game's bytes in the cartridge's battery-backed save RAM on the odd bytes from 200001, marked with their length and sum, which `save_ram` in `lyra.toml` (`target.Target.SaveRAM`) has `rom.GenesisCartridge` declare in the header (`std.game.save` the same bytes in a file, `screen.save_file()`, `--save PATH`) — **text**, a `Font`'s tiles written into a plane and a `TextBox` typing dialogue into the window a letter a few frames, given its words at every call — read from where it got to (`TextBox.at`, a byte offset; the words' bytes through `cstring_ptr`, never walked from their start), a row's letters written as a run from one address, and a press hurrying the rest `HURRY_LETTERS` a frame rather than typing it in one (`std.game.text`'s `TextBox` the same in sprites; `genesis_saves_test.go`, `TestRun_GameSavesAndTalks`) — **talk**, a conversation of `Line`s and `Choice`s (`const` tables, as Vega's dialogue editor writes them) played in a `TextBox` by a `Talk`: the speaker on the first row inside its margin (`TextBox.top`, the words a row under it) in `name_palette`, a frame (`TextBox.frame`, a 3×3 block of tiles, a 9-patch in cells) and `spacing`, room for a portrait sprite the game draws, the choices listed under the words — one a frame, `Talk.written` — and followed; **flags**, 256 the module holds for every talk, a bit each in 32 bytes, and the game reads and saves (`flag`, `set_flag`, `clear_flag`; `flags` and `keep_flags` a `[FLAG_BYTES]u8`, what `save.store` takes): a line said only while one is set (`needs`) or unless one is (`unless`), passed over to the next otherwise, and a line said or a choice picked setting one (`sets`) (`genesis_talk_test.go`; `std.game.talk` the same, its portrait raised over the box by `sprites.bring_to_front`; `TestRun_GameTalksFlagsChooseItsLines`) — a struct holding a string links, `runtime/genesis` defining a `free` that faults and never runs, as without `malloc` every box is static — sprites — **sprites taking turns** on a crowded line, the VDP leaving out the last in its list: those added after `sprites.take_turns()` start a figure further on each frame (`figure`, begun by the art for each entity; `std.sms.sprites` the same, its table written in three runs rather than moved, as a rotation in RAM ran past the vertical blank; `sprite_turns_test.go`) — **streamed sprites**, a sprite's frames kept in the cartridge and sent into slots of video memory by DMA as they are drawn (`sprites.streamed`, `Stream`; sent by `sprites.show` through `vdp.dma_to_vram`, which splits a copy at a 128 KB boundary of its source and holds the Z80's bus once `sound.init` says so, `vdp.guard_dma`; `genesis_stream_test.go`) — camera — **map columns and rows streamed by DMA**: what comes into view worked out where `scroll_map` is called and staged in RAM (`vdp.stage`, filled through `vdp.staged_from`'s pointer — a column or row walked along the map as `write_run` walks a row, a block's number read once, never `cell_at` a cell: a cutscene's pan staged a column every other frame and dropped the hero to 20 frames a second, 11/19), sent by `sprites.show` (`vdp.send_staged`) in the next vertical blank — a column by the VDP's auto-increment down the plane (`dma_to_vram`'s `step`), a row as a run — a frame ahead, the plane holding eight columns either side of the view and a row above and below it (`ROW_MARGIN`), a move past them sent at once — **a map no taller than the plane is held whole** (`held_whole`): its rows at their own places, none streamed, each column staged the plane's full height, since a row streamed past its foot was written blank over the row it wraps onto, which a split's part below may show; so a game that never calls `sprites.show` must call `vdp.send_staged` itself — **blocks** (`std.genesis.blocks`): a map's table as metatiles, 2×2 or 4×4 cells a block, the map a block number a square, read through `cell_at`/`rows`/`columns` by the camera, collision and entity alike, a width with `BLOCKS` set saying so (`genesis_blocks_test.go`) — **bands**, a plane's lines scrolled apart by the VDP's line scroll (`vdp.use_bands`, `Camera.scroll_bands`: a speed, a ramp, a drift and a ripple a band; a map repeating across the plane by `show_repeating`, which bands at their own speed need; the plane holding eight columns past each side of the view for a ripple; the line table a copy in RAM, sent by DMA in the vertical blank by `sprites.show` (`vdp.write_line`, `send_lines`) — runs of one word through `vdp.fill_lines`, four a turn through a pointer, and a plane scrolled whole rewritten only when it moved: the table had been a tenth of the overlook's frame (11/20); `genesis_bands_test.go`, and `std.game`'s the same in `planes.scroll_bands`, `game_bands_test.go`) — **columns**, a plane's 16-pixel screen columns rippled up and down by the VDP's column scroll (`vdp.use_columns`, `camera.scroll_columns` and its `ColumnWave`, at most `MAX_COLUMN_WAVE` (8) pixels, the row the plane holds past the view; each column the plane's scroll plus its offset, written through `vdp.columns_of`'s pointer and sent to VSRAM by `send_lines`, the other plane's columns its own scroll, rewritten only when it changes; the ripple's sine one read of a 256-step table; `genesis_columns_test.go`, alone and beside line scroll, and `std.game`'s `planes.scroll_columns`, `camera.scroll_columns`, drawn by `screen` a column of `COLUMN_TILES` tiles at a time, cut inside a tile, `TestRun_GameColumnsRipplePlanesUpAndDown`) — collision — a map's tiles' and its own colliders, one-way or not — entity, **pack** — what `std.compress.lz_pack` made unpacked on the 68000 through pointers into RAM (`pack.unpack`), and tiles through RAM into video memory (`pack.load_tiles`): Vega's games keep their tile sets, sprites and maps packed and unpack a scene's into an area of RAM (`pack_test.go`) — and sound — **what the game's loop starts or stops (an effect, a song, a track) changed with the vertical blank held** (`hold_vblank`): the interrupt plays it, and one landing inside a song's start ticked extended FM 3 before its operators were given out, so the hero's chord went wrong or right with the program's layout (`TestGenesis_SongStartedAsTheVerticalBlankComes`) — `std.chips.effects`' and `std.chips.music`'s bytes to the PSG's port, and the YM2612 given to **a Z80 driver** (`Z80_DRIVER`, hand-assembled, loaded by `sound.init`): it plays the DAC's sample from the cartridge through the bank window, a byte every 312 T-states whichever way through its loop, and makes the YM2612 writes the 68000 queues in its RAM between bytes, spaced so the chip is never written busy; the 68000 takes the Z80's bus once a frame only to copy what it made, the arithmetic done before — held through the music's frame, the sample stuttered every frame — in one loop (`queue_all`), the queue's head read only when the room counted runs out and its tail written once, before the frame's DAC command (`queue_shown`) — modules —
  Genesis-only, exercised by `examples/genesis` and `cmd/lyrac/genesis_test.go`),
  `std/game/` (the same runtime for every modern platform, on SDL3, in `f32` pixels at a fixed
  60 updates a second — `screen.UPDATES_PER_SECOND` and `UPDATE_MS`, as the consoles'
  `vdp.UPDATES_PER_SECOND` names their frames; a game moves by updates, never a measured time,
  and **is drawn between them** — `screen.blend()`, the clock's fraction to the next update
  (1 under `--frames`), slides a sprite marked `sprites.came_from` and a plane scrolled this
  update from where the update before had it; `sprites.clear()` counts the updates — and `screen.show` a frame's updates no clear counted (`sprites.count_update`), so a loop drawing no sprites does not slide its planes from long before — a plane
  written anew is a jump (`sprites.snap`), and an entity trails its sprites by `shown_at`;
  **tiles are 8 pixels unless a game says otherwise** — `screen.load_tiles`' `tile_size`, and a
  `tile_size` (default `collision.TILE`) on `hits_map`, `hits_map_moving`, `move_in` and
  `move_in_with`; **an entity lands and jumps** — `on_floor` set when a move in a map stops a
  fall, `jump()` leaving a floor at the kind's `jump_speed`, `move_kept_in(width, height)` moving through anything but out of a world that size (a level whose map has no collision), and `blocked_by(solid)` backing an entity its move took into another off it along the way it came (standing on it when falling; a solid that moved carries an entity resting on it and pushes one in its way — into the map or another solid, too: `in_map`/`in_map_with` (the map as `move_in`/`move_in_with` take it, one-way colliders not counted) say whether it is inside the map, and `squeezed` is a scene's generated `block()`'s answer; `was_x`/`was_y` are where each move started, set by `spawn` too, `meets_at` is `meets` elsewhere), alike on `std.genesis.entity` and
  `std.sms.entity` (`entity_test.go`'s `TestRun_EntitiesLandAndJump`); **a cutscene pans the camera** — `Camera.pan_to(x, y, speed)`, a step towards a point held inside the world along the straight line (the shorter axis its share) (on the Genesis setting `last_x`/`last_y` as `follow` does), and `centred_on` for the way back to what it follows (`TestGenesis_ACameraPans`, `TestRun_GameCameraPans`); **a cutscene walks an entity** — `walk_to(x, y, speed)`, a frame's step to a point at a speed of its own or its kind's top speed, nothing stopping it, facing the way it goes, on the Genesis's and the modern runtime's (`TestRun_EntitiesWalkWhereACutsceneSays`); **an entity follows a path** — `give_path(path, when_seen)`, `start_path()`, `stop_path()` (off it, before a game puts it elsewhere), `follow_path(points, waits)` at the path's speed or its kind's top speed, standing at a path's pauses, stopping, looping, going back and forth or leaving at the end (`path_finished`) — over points Vega bakes `PATH_STEP` (4) pixels apart, so a step is a shift and a multiply on every runtime (`TestRun_EntitiesFollowPaths`); **a console kind's `reach`** (written by Vega: its colliders' box on any frame; `NO_REACH` by hand) lets `meets` pass over a pair far apart without placing a collider (`TestRun_EntitiesMeetByReach`); **entities come in pools** — `alive` (an entity out of play meets nothing, is not blocked, follows no path and the game's generated `draw` skips it), `KIND.waiting()` for a pool's places, `despawn()`, and on any `[N]Entity` `spawn_at(x, y)` (the index, or -1 when all are in play), `in_play()`, `move_all()` (`TestRun_EntityPools`); **drawing is `std.<runtime>.art`** — a module apart from `entity` because it needs the camera, and the Master System's camera reaches its VDP, which a host program cannot build (so its SMS half is checked, not run, here): `Step`, the `Art` trait a game's art implements (`step`, `draw_frame`, `frame_shape`; Vega's `GameArt`), and `frame_in`/`finished`/`play_with` on an `Animation`, `play_with`/`draw_with`/`draw_once_with`/`follow_path_seen` on an `Entity`, and `draw_all_with`/`play_all_with`/`play_out_with`/`despawn_off_screen` on a pool (`TestRun_EntitiesDrawThroughArt`, `TestRun_ArtDrawsGrownTurnedAndParallax`); **how the screen fills the window** is `screen.set_fit` (`Whole`, the default,
  by whole numbers; `Letterbox`; `Stretch`; `Crop`, SDL's overscan; `Expand`, the size `open`
  was given the least shown and the screen grown along the window's longer side, so
  `screen.width()`/`height()` change with the window and a camera follows by
  `Camera.resize_view`), **how its art is scaled** `screen.set_look` (`Pixelated`, the default,
  nearest-neighbour; `Smooth`, filtered, for art drawn at a high resolution), **how large**
  `screen.set_art_scale(k)` (SDL's render scale under the presentation: a 1920 × 1080 screen
  at 5 shows 384 × 216 of the world at full resolution, `width()`/`height()` then in the art's
  pixels); **a HUD at the screen's own pixels** over art scaled up — a `Sprite`'s `unscaled`,
  placed in `screen.full_width()`/`full_height()`, and `std.game.text`, a string drawn as
  sprites from a `Font`, a grid of glyphs in the sprite art — `add_at` keeping it to a corner,
  edge or the middle of the screen as it changes size (`TestRun_GameDrawsAHUDAtTheScreensOwnPixels`); **a world smaller than the view is centred in it** (`std.game.camera`'s `inside`,
  `Camera.kept_inside` where a camera starts — the Genesis's camera keeps the corner, its
  planes wrapping); a tile set's art
  is laid out with a pixel's gutter round each tile copied from its edge (`tile_picture`), so
  a smooth tile never takes its neighbour's colour, and the window opens high density, at most
  three times the screen and within the display's room (`window_size`): screen, pad, planes, sprites, camera, collision, entity — the first std
  module to import `bindings`; its pure half mirrors the Genesis tests case for case and its
  screen is played headless by `--frames`/`--ppm`/`--hold` under SDL's dummy driver, both in
  `cmd/lyrac/game_test.go`; a `Sprite` also fades, tints, turns, grows and draws as light —
  what a console cannot — shown off by `examples/game/wisps.lyra`; `examples/game/walker.lyra`;
  **the world turns and zooms** about the screen's middle (`screen.set_turn`, a camera's
  `angle`/`zoom` through `Camera.turn_screen`): composed on a stage — a target texture covering
  the turned screen (`turned_cover`), the layers drawn shifted onto it — then drawn turned;
  the window plane and `fixed` sprites drawn upright after it; unturned, no stage at all
  (`TestRun_GameScreenTurnsTheWorld`, `examples/game/turner.lyra`);
  **a flat plane may repeat down as well as across** (`planes.set_repeats_down` beside
  `set_repeats`: rows past the map's foot or above its top its own again, a row mod the
  height — a sky that goes on however far the view does; `TestRun_GamePlaneRepeatsDown`);
  **a plane may be bent round a planet** (`planes.set_ring`, `std.game.ring`'s `Ring`): its
  columns round it clockwise from the top, its rows down to the core, every column the same
  angle; drawn as two textured triangles a tile (`draw_ring`), culled by row and by cell; a
  game moves, lands and collides in **the unrolled map**, the map functions' trailing `wraps`
  (`collision.covered`, `Entity.move_in_with` bringing `x` and `was_x` back round, and leaving
  the top edge open — above it is sky a jump rises into), and only
  drawing bends it (`Ring.world_at`/`unrolled_at`/`angle_at`/`placed`); **a camera may look at
  a planet** (`Camera.ring`): `follow` takes the unrolled map's rectangle, finds it in the world
  unclamped, **keeps it in the view's middle whatever the zone** (the screen turns about its
  middle, so a zone let the planet swing round a point the player was not on) and turns so its
  ground is below it, `shown` places and turns what is drawn there
  (`std.game.art`'s entity drawing asks it), and `sees` counts the turned screen's corners
  (`TestRun_GameRingPlanesWrapRoundAPlanet`, `TestRun_GamePlanetPlaysItself`,
  `examples/game/planet.lyra`);
  **rigid bodies** (`std.game.bodies`), for any 2D game: circles, boxes and regular polygons
  with mass and spin in a `Space`, each pulled by its own `gravity` along the space's way down
  (`down_x`/`down_y`) or towards a `Ring`'s middle, slowed by its `slowing` (a game seen from
  above), meeting other bodies by `layers`/`mask` as colliders do and landing on a map's tiles
  and its own colliders (`step_with`; one-way ones passed through) — **in the world, not the
  unrolled map**: each tile near a body placed where the ring draws them. **A game living in the
  map places and reads bodies there** (`add_at`, `drive_at`, `map_place`: the same calls flat
  and round), and **an entity may be a body's picture** (`std.game.entity`'s `rigid_body`,
  `driven_body`, `body_middle`, `ride`: its first collider's box the shape) — what Vega's
  generated `step_bodies` does. Solved by sequential impulses with friction and a bounce,
  **warm-started** from the last step's contacts (without it a pile creeps), then pushed apart
  past a slop. **A tile's side against a full neighbour never pushes** (`Placed.open`,
  `leaves_through`): a join between tiles otherwise kicks what rests across it. A **driven**
  body (`drive`, turning the short way round) is the game's — a hero placed each update — and
  pushes the rest; **what it squeezes against the ground is pushed out however hard**, so speeds
  are capped after the solve as well as before, and its `pressed` (how far it is still in them)
  lets a game back it off a jam (`Entity.held_back`); **a driven body standing on a rigid one**
  (its push from below, within 45° of up) pushes nothing — it is lifted and carried instead
  (`Space.carried`, `Entity.carried_by`), its touch skipped by the solver, and **weighs on it
  as a force** — its `mass` (`driven`'s, `driven_body`'s density) times its `gravity`, down
  there, given at the points it stands on before the solve (`weigh`), so a plank tips under it.
  **A body may be `fixed`** (never moved, of endless mass, met and landed on: `moves()` is the
  one test, not driven and not fixed) and **pinned** (`Space.pin`, `pin_middle`: a point of one
  body held to a point of another or of the world, each turning about it, solved with the
  touches and closed after the move; pinned bodies do not meet) — a seesaw. **Several planets in
  one world**: a `Space`'s `planets`, each body on one (`Body.planet`, `add_at`'s `planet`), its
  ring for its pull and map, and a step in parts (`begin_step`, `touch_planet[_with]` a planet's
  map, `end_step`); an entity's `grounding` (`std.game.ring`'s `Grounding`: the camera's
  planet, `InWorld`, `OnPlanet(ring)`) says where its place is measured, so one on the far planet
  is drawn there (`Camera.grounded`, `art`'s `view_of`); **`std.game.flight`**: a `Craft` in
  the world pulled by the nearest planet only, thrust and turned, landing on a planet it touches
  gently and upright (`touch`, the game's map test) and standing in its unrolled map — or, the
  engine's `crashes` set (a lunar lander's rule), wrecked there, `crashed`, still until
  `land_at` puts it back; `safe_on` says beforehand which a touch would be; with the engine's
  `burn`, thrust spends the craft's `fuel` and an empty tank thrusts nothing (`burns`,
  `refuel`) — and the way
  up there (`up_angle`, `ring.up_angle_at`) a camera keeps — `Camera.follow_in_world`,
  `ease_angle`, `ease_zoom` — the same up on the ground and in the sky, so taking off and
  landing turn nothing (`TestRun_GameCraftsFlyBetweenPlanets`). **`--script UPDATE:BUTTONS;…`**
  plays pad 1 update by update under `--frames` (`follow_script`), what a check flies a game by
  (`TestRun_GameBodiesFallTumbleAndRest`, `examples/game/planet.lyra`);
  **on a phone** the screen is the whole display in real pixels, landscape, with an on-screen
  pad (`pad.touch_layout`, drawn in real pixels beside the game, `--touch` scripting it), a
  pause while the app is away, and `--ppm` sampling the game's own pixels back out of the
  scaled window — the walker's frame in the Simulator is the Mac's byte for byte; **sound**,
  `std/game/sound.lyra`: the PSG and the YM2612 run in the game on the Genesis's master clock
  (`Synth`, which an editor may preview through, a register at a time) and streamed to SDL
  a sixtieth of a second an update, or with `--frames N --wav FILE` written to a WAV instead
  of a device. **`Synth.write_fm` waits for the busy flag to rise before waiting for it to
  fall**: it rises cycles after the data, and an address written before the held value's
  operator slot came round dropped it — most of a patch, silently (`sound_test.go` hears
  the silenced operators' third harmonic if it happens again). An FM pitch is checked by
  the spectrum, never zero crossings, which the YM2612's ladder moves),
  `std/chips/` (sound chips, written once for every console and runtime that has them: the
  SN76489 PSG and the YM2612, cycle-exact — **held bit for bit to BlastEm's PSG and to
  Nuked-OPN2 by the Sheliak emulator's `tests/psg.sh` and `tests/ym.sh`**, which use these
  modules, so a change to either chip is run there; `resample` (by area, between steady
  rates); `effects`, the sound-effect player `std.genesis.sound` and `std.game.sound`
  share — the bytes the PSG is sent each frame, and for an FM effect (on channel 6, a patch,
  `ym2612.FmPatch`, keyed on at its first step and off after its last so its release rings)
  the YM2612's register writes; a **sampled** effect (`Effect.sample`, the game's sample k)
  takes FM 6's DAC for `count` frames, through `music.effect_dac` and `update_sampled` /
  `update_music_sampled` (the effects' YM2612 writes after the song's, so its DAC mode wins
  the frame it lends FM 6) — no heap, so the 68000 runs it; and `music`, the song player
  both runtimes run under the effects (`update_music`): a tracker's ten channels (thirteen
  in a song whose FM 3 is extended, `Tune.extended`: its operators 2–4 channels of their own,
  each keyed through register `28` on the chip's special mode, as Furnace's extended CH3), Furnace's
  effect numbers, pitch in 64ths of a semitone, a game's tables read through the
  `MusicData` trait, a channel an effect plays on left to it; a note's envelope (a PSG
  sound's or an FM instrument's steps) loops and waits at its release as Furnace's macros
  do, two speeds alternate a row each, and a song's tick rate need not be 60 Hz (an owed
  tick carried, at most two a frame); **a steady channel** — a held note nothing changes, its
  envelope held at its last step or its release, or a silent channel nothing slides — is not
  worked out again until something does (`MusicChannel.steady`, cleared by every change and
  by `tables_changed`; checked against the player before it, write for write, COMPLETED.md
  10/16 and 11/18), and FM 3's keys are looked at only when one of its voices was worked
  on (`ch3_due`); **a voice's methods take `self: ref`** — by value, each call copied its
  80 bytes; a sampled instrument (`Sample`) on FM 6 turns it into
  the DAC and the player says what the DAC plays (`MusicPlayer.dac`) — the runtime streams
  it, `std.game.sound` in its chip, the Genesis's Z80 from the cartridge — both through
  `dac_byte`'s level tables, so it is the same sound on each; `std.game.sound` mixes the
  chips at Furnace's levels, checked against its renders; `i32`/`i16` and in place, for
  the 68000's frame; tested in `cmd/lyrac/sound_test.go`, on both runtimes); **tracks** — long
  recordings, music or a voice — by the same names on both runtimes: `std.game.track` decodes
  a compressed file as it plays (`bindings.audio`), resampled and mixed over the chips through
  `std.game.sound.mix_in` (whose output is **stereo**, the chips the same on both sides) — a
  song started stops the music track, which watches `sound.songs_started` (the import goes
  one way) — and
  `std.genesis.track` plays 8-bit bytes the game `embed`s on the DAC — **the DAC one source a
  frame**: a sampled effect, a voice, the music track, the song's notes (`follow_chosen`); a
  track's place kept while unheard, so the music comes back where it has got to; DAC mode on
  for a track and FM 6 lent it; and **no 64 KB limit**, the position a byte and 65536ths and
  the driver's 16-bit count topped up by a `TUNE` as a long sample plays, exact once its end
  is near (`cmd/lyrac/genesis_track_test.go`, `track_test.go`); **a Genesis entity's `angle`
  and `size`** (degrees, percent; drawing only) reach `std.genesis.art`'s `Art.draw_frame`, whose
  `choose_variant` picks the nearest of a sprite's pre-rendered angles and sizes and the flips
  (a half turn is both, a mirrored turn the opposite angle flipped across;
  `genesis_variant_test.go`), `std/ffi.lyra`, `std/io.lyra`
  (files and directories over libc; `walk_dir` is a tree's files, sorted, depth first, the
  caller's `keep` pruning, a symlinked directory never followed — what lyrafmt, lui and
  lyra-md walk with; tested against Go's `filepath.WalkDir`), `std/compress.lyra`
  (inflate, gunzip, LZMA, LZMA2, CRC-32, `lz_pack`/`lz_unpack` — LZ4's sequences, the offsets big-endian, for the 68000 to undo; held to the format's description by `pack_test.go` — and `deflate`/`zlib_deflate`/Adler-32 —
  zlib level 6's hash chains and lazy matching, each block dynamic, fixed or stored, whichever
  is smallest; tested against Go's `compress/flate`, `compress/zlib` and `compress/gzip`),
  `std/hdr.lyra` (Radiance HDR read into linear RGB floats, flat and run-length rows; the 3D
  viewer's environment; `hdr_test.go`), `std/png.lyra` (read, and written as 8-bit RGBA, each row's filter the one whose bytes sum
  smallest, deflated; both tested against Go's `image/png` in `cmd/lyrac/png_test.go`, which
  holds the size written within a quarter of Go's encoder), `std/base64.lyra` (standard alphabet, padded, strict; tested
  against Go's `encoding/base64`), `std/xml.lyra` (read, and printed indented by `pretty_print`; reading tested against Go's
  `encoding/xml` in `cmd/lyrac/xml_test.go`), `std/svg/` (in progress: the tree of
  `<svg>`, `rect`, `circle`, `path` data, others kept by name; `cmd/lyrac/svg_test.go`, with
  resvg's `simple-case.svg` when `tools/resvg-tests.sh` has fetched it), `std/tinyvg/` (TinyVG
  read into a value, `parse.lyra`, its text form `.tvgt` into the same value, `text.lyra`, and
  drawn into RGBA by a rasteriser of its own, `render.lyra` — scanned fills by the even-odd
  rule, lines by distance, in linear light — since `ui.tess` holds only convex shapes and `std`
  does not import `ui`; `cmd/lyrac/tinyvg_test.go` builds each file byte by byte, and plays
  `examples/ui/tinyvg.lyra`, a viewer, headless), `std/zip.lyra`, `std/sevenzip.lyra` (its test archives
  are `pkg/backend/llvm/testdata/sevenzip/`, made by the `make.sh` beside them),
  `std/rar.lyra` (RAR 5; `testdata/rar5/`, libarchive's archives and hand-built filter ones —
  its README says where each came from; never unRAR's code, whose licence forbids it).

## Testing

```bash
go test ./...
go test -run TestFunctionName ./pkg/...
UPDATE_GOLDEN=1 go test ./pkg/analyzer/collector/tests/...   # regenerate goldens
tools/resvg-tests.sh      # resvg's SVG suite into cmd/lyrac/testdata/svg/resvg/ (untracked, pinned)
```

**resvg's SVG test suite is fetched, not tracked** (25 MB): `tools/resvg-tests.sh` pins a
commit, sparse-clones it into `build/deps/`, and copies its tests (each SVG beside the PNG it
should render as), resources and fonts into `cmd/lyrac/testdata/svg/resvg/` (gitignored), a
`COMMIT` file there making a second run a no-op. The workspace's `setup.sh` runs it. A test
using it skips when the folder is not there, as CI's checkout has none.

**Collector golden tests** (`pkg/analyzer/collector/tests/`): `runGoldenTest(t, source,
"name")` (no extension) against `testdata/*.golden`; a new golden is created and fails on
first run. **The comparison is byte for byte.** It trimmed lines and collapsed whitespace
until 09/24, which let five hand-edited goldens pass in shapes the printer does not
produce — found by the Lyra collector reading the same files strictly. A golden is machine
output; do not reintroduce leniency to make one pass.
`parseAndCollect(t, source)` returns `program` and `table` directly.

**Typechecker tests** (`pkg/analyzer/typechecker/tests/`):
`res := parseCollectAndCheck(t, source, false)`, then `assertNoErrors(t, res)` or
`assertErrorsAre(t, res, "msg1", …)`; `res` has `program`, `symTable`, `typeTable`, `errors`.
This harness has **no prelude** (see rule 13): a test that needs it — including one for a
diagnostic whose fix names a standard-library function — belongs where the prelude is real
(`cmd/lyrac` tests, or the backend's `…WithPrelude` helpers).

**Backend tests** (`pkg/backend/llvm/`) compile and run IR; see its README for
`sanitize_address` (rule 6) and the binary cache.
- **Run ASan binaries through `buildAndRunASan`/`buildAndRunASanWithPrelude`, never a bare
  `exec.Command`.** `asanOptions` enables leak detection where LeakSanitizer exists (Linux: CI
  and `./asan.sh`) and disables it on macOS, so a leak fails on Linux only.
  `buildAndRunLSanWithPrelude` is for leak-specific tests and skips off Linux.
- Run `./asan.sh` (workspace root) before pushing memory-model work: clang-15's typed
  pointers reject mismatches Apple clang cannot see.

**A test must not depend on the shell's `LYRA_STD` or `LYRA_NO_PRELUDE`.** Both change what
resolution finds, so `cmd/lyra-lsp` and `cmd/lyrac` clear them in `TestMain` and each test that
needs the standard library sets it itself. A package that resolves modules through
`modules.DefaultRoots`/`DefaultOptions` and lacks such a `TestMain` passes in CI and fails
wherever a developer exported one — which once read as a flaky race for a day.

**`cmd/lyrac`'s tests run in parallel; lyrac runs as a process of its own.** `captureRun`
starts this test binary as lyrac (`asLyrac`, `LYRAC_TEST_AS_LYRAC`), never `run` in-process,
and a test sets the environment for what it starts with `setenv(t, …)` — not `t.Setenv`, which
changes the process's and forbids `t.Parallel` — and starts programs and tools with
`command(t, …)`, which carries it. A new test calls `t.Parallel()` unless it calls the compiler
in-process with the process's environment or globals (`watch`, `linkFlags` with its seams
swapped, `useColor`) or drives the Simulator; those stay serial, and Go runs them before the
parallel ones. Under `-cover` the lyrac processes write coverage where the test binary does,
so it still counts. **A test of what a `ui` program (or `lui`) does builds it at `-O0`**
(`captureRunUnoptimized`): clang's optimizer is nearly all of building a program holding `ui`
(33.5 s against 3.2 s), and those tests ran 90 s each on CI at `-O2`; the backend's suite
holds codegen to every `-O` level. `TestRepo_EveryLyraFileChecksUnderBothRoots` checks its
files in parallel subtests, a file a process.

**A test file's name can silently exclude it.** A final `_arm`, `_ios`, `_js`, `_plan9`,
`_android`, `_wasm`, `_mips`, `_s390x`, `_windows` (any GOOS/GOARCH) segment is a build
constraint — `match_unreachable_arm_test.go` never runs on arm64 and `go test` prints `ok`.
`go list -f '{{.IgnoredGoFiles}}' ./...` must be empty on this repo.

## Current Development Focus

**`lyrafmt` — the formatter written in Lyra — as the self-hosting probe** (`todo.md`,
Modules and tooling). The round-trip baseline, indentation, spacing and inline-block rules
are in, the repo is formatted by it, a directory argument is every `.lyra` file beneath it,
and both editors reach it through `lyra-lsp`. **Line breaking landed 09/19** — 90 columns,
comma lists exploded one element per line, **method chains** a line per call, **boolean
conditions** after the operator and **the body after `=>`** on its own line (09/21), and an
inline block or struct literal opened and closed on the line before a list in it (11/11) — and
**CI runs `lyrafmt --check .`** over the repo,
skipping what `.lyrafmtignore` names (the compiler's fixtures, one of which is meant not to
parse), and **`tools/hooks/pre-push` runs the same check on each pushed commit** (its
`.lyra` files exported, not the working tree), refusing a push CI would fail; the workspace's
`setup.sh` installs it (`core.hooksPath`), `git push --no-verify` skips it once. Its
value is that it
keeps finding **compiler** bugs rather than formatter ones: a `let … else` use-after-free, a
destructuring release that never happened, and an interpolation that swallows source to the
next `}` — each found by the first Lyra program large enough to hit them.

**`examples/SDL3/` does the same for FFI**: SDL3 bindings grown one example at a time
towards an NES-style game (ladder in `todo.md`). Its first rung found that a computed `u8`
crossed to C without `zeroext` (COMPLETED.md 09/25).

**`bindings.imgui` and its generator do the same for Vega** (the retro-console studio in
the private `vega` repo): the first binding generated rather than written, by a Lyra
program (`bindings/imgui/gen/gen.lyra`) reading dear_bindings' JSON. Its first run found
that equality on a recursive type (`Maybe<JsonValue>`) overflowed lyrac's stack, and the
binding's in-out pointers are why a `mut` scalar is by reference (COMPLETED.md 09/27).
**`bindings.imgui.ui`** (an interface as a tree of values, with components and scoped
style sheets — the layer `.lui` markup is generated into by `tools/lui`) found that a global read from a
function above its declaration went untyped and so unretained (COMPLETED.md 10/19).

**`ui/` does the same for a GUI written in Lyra** (`ui/README.md`): a display list drawn as
triangles through SDL3, behind `Platform`/`Renderer` traits a later backend implements, and
since phase 2 text, a constraints layout and a styling cascade above it (gate:
`examples/ui/settings.lyra`), since phase 3 interaction (gate: `examples/ui/form.lyra`,
a form that works from the keyboard), since phase 4 markup and reload (gate:
`examples/ui/components_view.lui`, `lui`'s ui target, with commands, subscriptions and
`lyrac run --live`), and since phase 5 a layout cache, frames drawn on demand, batched draws
and VoiceOver through AccessKit; CSS's overflow scrolls any element and the window
(`examples/ui/overflow_view.lui`). Its first module found that a type imported under an
alias was unknown inside a declaration, and that a constructor alias cannot separate two
constructors of one name; making `Node` generic in its events found that no generic struct
could be record-updated, that a generic struct's `[]` default had one type for every
instantiation, and three places a generic call's solve gave up early (COMPLETED.md 10/21).

**`examples/calendar` does the same for dates**, and **`examples/schedule/when.lyra` for
zones**: `std.temporal`, after the web's Temporal API, grows only as they need it (the month
grid 09/18; `TimeZone`, `Instant`, `ZonedDateTime` and the disambiguation rules 09/22).
`PlainDate` is a day count rather than three fields because Lyra has no field privacy — see
LANGUAGE.md. The scheduler is the zone work's forcing function and its proof: it prints the
next occurrences of a recurring event, which needs a local time resolved when the clock
shows it twice or not at all, and calendar arithmetic that keeps the wall clock across a
transition.

**`lyra-md` is the standard library's forcing function**, and the deliberate contrast with
lyrafmt: an *ordinary* program — text, files, collections — whose every hand-written helper
is a gap in `std`. The block level landed 09/17 and took `lines`, `strip_prefix` and
`strip_suffix` to the prelude with it. Additions follow the program; a standard library
written against imagined callers grows functions nobody calls.

The typechecker is **maintenance rather than build-out**. Match exhaustiveness is built
(Maranget pattern matrices for tuple and `data`, plus arrays, runes and structs —
`pkg/analyzer/typechecker/README.md`), and so is the FP/imperative purity work
(`pkg/analyzer/checker/README.md`), which has one open question left, impurity of imported
functions. What turns up now is a *position that accepts a value it should refuse* — a
`data` payload that truncated a literal in silence, a bound on a generic type's parameter
that parses and is never read. Reproduce a README "Open" marker before believing it: of the
three standing on 09/16, one was stale, one pointed at a `todo.md` item that never existed,
and the real bug was in a position none of them named.

Codegen is pre-release but broad (closures, generics, strings, arrays, `match`, traits, `?`,
Perceus); the backend README is the inventory and `todo.md` the gaps.
