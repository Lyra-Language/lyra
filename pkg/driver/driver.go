// Package driver is the single entry point to Lyra's front-end pipeline. It runs
// parse → collect → standalone checker passes → typecheck → purity on a source
// unit and returns the typed program together with every table a later stage
// (e.g. codegen) needs, plus the normalized diagnostics from every pass.
//
// It exists so the pipeline has one definition that any front-end consumer
// shares. Both user-facing tools resolve an import graph and then call
// AnalyzeUnits — the compiler (cmd/lyrac) and the LSP server (cmd/lyra-lsp) —
// while Analyze serves a caller holding a lone snippet. Anything that wants a
// typed program, the backend included, starts here.
package driver

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Lyra-Language/lyra/pkg/analyzer/captures"
	"github.com/Lyra-Language/lyra/pkg/analyzer/checker"
	"github.com/Lyra-Language/lyra/pkg/analyzer/collector"
	"github.com/Lyra-Language/lyra/pkg/analyzer/ownership"
	"github.com/Lyra-Language/lyra/pkg/analyzer/typechecker"
	"github.com/Lyra-Language/lyra/pkg/ast"
	"github.com/Lyra-Language/lyra/pkg/ast/symbols"
	diag "github.com/Lyra-Language/lyra/pkg/diagnostic"
	"github.com/Lyra-Language/lyra/pkg/modules"
	"github.com/Lyra-Language/lyra/pkg/parser"
	"github.com/Lyra-Language/lyra/pkg/target"
	"github.com/Lyra-Language/lyra/pkg/types"
	"github.com/Lyra-Language/lyra/pkg/typetable"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Result is the full output of the front-end pipeline for one source unit. On a
// fatal parse failure Program and the tables are nil and Diagnostics holds only
// the parse error; otherwise every field is populated (Diagnostics may still
// contain errors from a later pass).
type Result struct {
	Program     *ast.Program
	SymbolTable *symbols.SymbolTable
	ScopeTable  *symbols.ScopeTable
	TypeTable   *typetable.TypeTable
	MethodTable *typetable.MethodTable
	// Instantiations are the generic specializations the program uses (each call
	// site's solved type variables); the backend emits one function per distinct set.
	Instantiations *typetable.InstantiationTable
	// ConstraintChecks are the newtype-constraint checks the backend emits at run time:
	// the construction sites the typechecker could not settle statically (08/13). Only it
	// knows what it proved, so it publishes them rather than having codegen re-derive it.
	ConstraintChecks *typetable.ConstraintTable
	Ownership        *ownership.Table
	// OwnershipBySpec holds a *separate* ownership table per generic specialization,
	// keyed by the instantiation's Key(). A generic body's decisions turn on whether
	// its values are reference-counted, which is a property of the type *argument* —
	// so it is analyzed once per instantiation, and the backend consults the table for
	// the specialization it is lowering. The tables cannot be merged: they are keyed
	// by AST node, and the same node carries different annotations per instantiation.
	OwnershipBySpec map[string]*ownership.Table
	// OwnershipByMethod is the same thing for **trait-impl method bodies**, keyed by
	// typetable.Resolution.SpecKey(). It is separate from OwnershipBySpec only because
	// the two are keyed differently; the reason both exist is identical.
	//
	// Until 08/03 there was no ownership analysis for a method body at all — generic or
	// not — so a method holding a managed value emitted no retains and no releases.
	OwnershipByMethod map[string]*ownership.Table
	Captures          *captures.Table      // each lambda's free variables (its closure environment)
	RangeSafety       *checker.SafetyTable // overflow ops the backend may leave unchecked
	// Links are the libraries `@link("m")` names across every module in the compile,
	// **sorted and deduplicated**. `lyrac build` passes one `-l<name>` for each.
	//
	// Sorted for the reason Resolution.SpecKey sorts its bindings: a build must not wobble
	// between runs. Collected here rather than by the CLI because the requirement is a
	// property of the *program* — a module that wraps libm carries its own need, and no
	// consumer should have to know about it.
	Links []string
	// Packages are the pkg-config packages `@link(…, pkg: "sdl3")` names, sorted and
	// deduplicated like Links: where the libraries are, which `lyrac` asks pkg-config for
	// so a library outside the linker's default search path needs no `LIBRARY_PATH`.
	Packages []string
	// Target is what the program is compiled for, from the `lyra.toml` governing the
	// entry file (package target): the host when there is none.
	Target target.Target
	// EntryFile is the file the compile was entered at (the last unit): its `main` is the
	// program's, whatever an imported module declares by that name.
	EntryFile   string
	Diagnostics []diag.Diagnostic
}

// HasErrors reports whether any diagnostic is error-severity. A compiler should
// stop before codegen when this is true; a language server publishes anyway.
func (r *Result) HasErrors() bool {
	for i := range r.Diagnostics {
		if r.Diagnostics[i].Severity == diag.SeverityError {
			return true
		}
	}
	return false
}

// Errors returns only the error-severity diagnostics, preserving order.
func (r *Result) Errors() []diag.Diagnostic {
	var out []diag.Diagnostic
	for i := range r.Diagnostics {
		if r.Diagnostics[i].Severity == diag.SeverityError {
			out = append(out, r.Diagnostics[i])
		}
	}
	return out
}

// Analyze runs the complete front-end pipeline on source and returns the typed
// program, its tables, and every diagnostic produced, normalized to
// diag.Diagnostic. Diagnostics are appended in the same order the passes run
// (parse → collect → pre-typecheck checks → purity → post-typecheck checks →
// type errors), so callers get a stable ordering.
func Analyze(source []byte) *Result {
	tree, err := parser.Parse(string(source))
	if tree == nil && err == nil {
		err = fmt.Errorf("parser returned nil tree")
	}
	if err != nil {
		res := &Result{}
		res.err(ast.Location{}, "", fmt.Sprintf("parse error: %v", err))
		return res
	}
	return AnalyzeUnits([]modules.Unit{{Source: source, Tree: tree, Root: tree.RootNode()}})
}

// AnalyzeUnits runs the pipeline over several already-resolved source units — the
// multi-module entry point, with Analyze as the single-unit case.
//
// The units are collected into **one** program with one symbol table rather than
// analyzed separately and linked. For a single-package, one-process build that is the
// right shape: every pass after collection (typecheck, ownership, captures, the
// checkers) reaches across the whole program and the backend emits one LLVM module, so
// splitting the front end into independently-analyzed units would mean teaching all of
// them to work across unit boundaries for no benefit yet. Separate compilation is a
// later concern, and the one that would justify that cost.
//
// Each unit's diagnostics are stamped with its file, since a line and column alone
// cannot say which file they came from once there is more than one.
func AnalyzeUnits(units []modules.Unit) *Result {
	return AnalyzeUnitsCached(units, nil)
}

// AnalyzeUnitsCached is AnalyzeUnits with an optional CollectCache, which reuses the
// collection of every unit but the last. Passing nil is exactly AnalyzeUnits.
func AnalyzeUnitsCached(units []modules.Unit, cache *CollectCache) *Result {
	res := &Result{}
	if len(units) == 0 {
		res.err(ast.Location{}, "", "no source units to analyze")
		return res
	}

	prelude := preludeOf(units)
	graph := modules.ImportGraph(units)
	// The boundary is "everything except the file being edited": units arrive in
	// dependency order with the entry file last.
	boundary := len(units) - 1
	res.EntryFile = units[boundary].File
	key := prefixKey(units, boundary, prelude, graph)

	var c *collector.Collector
	start := 0
	prefixStatements := 0
	if snap := cache.get(key); snap != nil {
		c = snap.Restore(units[0].Source)
		start = boundary
		prefixStatements = snap.StatementCount()
	} else {
		c = collector.NewCollector(units[0].Source)
	}
	// Named before any file is walked: type registration happens *during* the walk, so
	// a prelude module set later would leave every type registered before it unable to
	// tell a prelude name from a user one. Set on a restored collector too — they are
	// part of the key, so the values match what the snapshot was built with.
	c.SetPreludeModule(prelude)
	// Likewise before the walk: a declaration that takes a name an imported module
	// exports is keyed apart from it, and a type is keyed as it is registered.
	c.SetImports(graph)
	broken := map[string][]ast.Location{}
	for i, u := range units {
		// Parse diagnostics are per unit and cheap, so they are recollected for the
		// reused prefix too rather than being carried in the snapshot — one fewer thing
		// the snapshot has to be right about.
		before := len(res.Diagnostics)
		syntax := collectParseErrors(u.Root, u.Source)
		res.Diagnostics = append(res.Diagnostics, syntax.diags...)
		stampFile(res.Diagnostics[before:], u.File)
		if len(syntax.broken) > 0 {
			broken[u.File] = append(broken[u.File], syntax.broken...)
		}
		if i < start {
			continue
		}
		if i == boundary && cache != nil && start == 0 {
			// About to collect the edited file: capture everything before it.
			snap := c.Snapshot()
			cache.put(key, snap)
			prefixStatements = snap.StatementCount()
		}
		c.AddFile(u.Root, u.Source, u.File, u.Path)
	}
	parseDiagnostics := len(res.Diagnostics)
	if prelude != "" {
		tree, err := addFixedImpls(c, prelude, c.FixedFormats())
		if err != nil {
			res.err(ast.Location{}, "", "generating the fixed-point impls: "+err.Error())
			return res
		}
		if tree != nil {
			defer tree.Close()
		}
	}
	program, symTable, scopeTable, collectorErrors := c.Finish()
	res.Program, res.SymbolTable, res.ScopeTable = program, symTable, scopeTable
	// Before every pass: an aliased constructor import is erased into the constructor's own
	// name, each use's module recorded, and the uses it rewrote count the import as used
	// (lyra-W004, below).
	aliasedConstructorUses := eraseConstructorAliases(program, symTable)
	// An aliased trait import likewise: an impl, a bound and a path name the trait itself.
	aliasedTraitUses := eraseTraitAliases(program, symTable)
	// And a constructor, struct literal or pattern written through a namespace
	// (`shapes.Circle(2)`) takes its bare name, its module recorded. After the aliases, so
	// the bare name it leaves is never taken for one.
	qualifiedDiags, qualifiedUses := eraseQualifiedNames(program, symTable)
	res.Diagnostics = append(res.Diagnostics, qualifiedDiags...)
	// And a constructor written as a function value becomes the lambda that applies it.
	eraseConstructorValues(program, symTable)
	// And an array sized by a named `const` takes the number it names (`[MAX]u8` → `[8]u8`).
	foldConstArraySizes(program, symTable)
	res.Diagnostics = append(res.Diagnostics, shadowWarnings(symTable)...)
	res.Diagnostics = append(res.Diagnostics, constructorShadowWarnings(program, symTable)...)
	for _, rawErr := range collectorErrors {
		if ce, ok := rawErr.(diag.Diagnostic); ok {
			res.Diagnostics = append(res.Diagnostics, ce)
		} else {
			res.err(ast.Location{}, "", rawErr.Error())
		}
	}

	// The standalone AST checker passes, which run before typechecking and need nothing
	// from it. The driver's job here is only to run them in order and collect: each
	// returns diagnostics carrying their own severity.
	//
	// Ten identical three-line loops stood here, because ten passes each declared their
	// own `{Code, Message, Location}` struct with an identical `Error()` for the one
	// thing they all report, and the driver unpacked each back into a diag.Diagnostic
	// field by field.
	for _, diags := range [][]diag.Diagnostic{
		checker.CheckUseBeforeDeclaration(program),
		checker.CheckReturnOutsideFunction(program),
		checker.CheckBreakContinueOutsideLoop(program),
		checker.CheckAwaitOutsideAsync(program),
		checker.CheckTryOutsideResult(program, symTable),
		checker.CheckYieldOutsideGenerator(program),
		// The unsafe-context policy (lyra-E011): a raw-pointer operation or a call to
		// an `unsafe` function needs an enclosing `unsafe` block or function, and
		// unsafe-ness does not leak across a lambda boundary. Written and tested since
		// 07/xx and *not* run between 08/13 and 08/18, because its advice was to write
		// an `unsafe` block that was itself an unknown expression — a diagnostic whose
		// fix does not compile is worse than none. Pointers lower now, so the advice can
		// be followed and the check is back.
		checker.CheckUnsafeOutsideUnsafe(program),
		checker.CheckRecursiveTypes(program),
		checker.CheckEffectBounds(program),
		// Generic parameter lists, reconciled against the signature they belong to. It
		// runs before typechecking because reporting at the *declaration* is the point —
		// the failure it closes is a diagnostic landing at a call site or in the backend
		// instead. It was already appended rather than unpacked, being the one pass that
		// reported both severities: an undeclared type variable is an error, a
		// declared-but-unmentioned one a warning. Every pass here carries its own
		// severity now, which is what lets them share this loop.
		checker.CheckGenericParams(program, func(name string, loc ast.Location) bool {
			_, ok := reachableConst(symTable, name, loc)
			return ok
		}),
	} {
		res.Diagnostics = append(res.Diagnostics, diags...)
	}

	// Typecheck: AST → TypeTable (+ MethodTable for dispatch resolutions).
	//
	// With a cache, the statements the collect snapshot covered are already checked, and
	// the run resumes after them. The boundary comes from the snapshot rather than being
	// recomputed: `Finish` may append statements (a synthesized derive), so the count at
	// snapshot time is the only thing that reliably says where the prefix ends.
	tt := typetable.New()
	var typeErrors []typechecker.TypeError
	var tc *typechecker.TypeChecker
	if ts := cache.getTypes(key); ts != nil && ts.Statements <= len(program.Statements) {
		tc = typechecker.NewFrom(symTable, scopeTable, tt, ts)
		typeErrors = tc.CheckFrom(program, ts.Statements)
	} else {
		tc = typechecker.New(symTable, scopeTable, tt)
		if cache != nil && prefixStatements > 0 && prefixStatements <= len(program.Statements) {
			typeErrors = tc.CheckSplit(program, prefixStatements, func(snap *typechecker.Snapshot) {
				cache.putTypes(key, snap)
			})
		} else {
			typeErrors = tc.Check(program)
		}
	}
	res.TypeTable = tt
	res.MethodTable = tc.MethodTable()
	res.Instantiations = tc.Instantiations()
	res.ConstraintChecks = tc.ConstraintChecks()

	// Capture analysis: each lambda's free variables, which the backend copies
	// into a closure environment. It reads the TypeTable for each captured
	// binding's type, so it runs after typechecking — and *before* purity as of
	// 08/12, because whether constructing a nested lambda allocates is exactly
	// whether it captures (a capturing closure heap-boxes its environment; a
	// capture-free one shares a pinned static), and `noalloc` has to charge that.
	res.Captures = captures.Analyze(program, symTable, tt)

	// Purity must run after typechecking — it consumes the resolved MethodTable —
	// and after captures, which is how it knows a closure construction's cost.
	purityErrors, purityWarnings := checker.CheckPurity(program, symTable, scopeTable, tt, tc.MethodTable(), res.Captures)
	res.Diagnostics = append(res.Diagnostics, purityErrors...)
	// Appended rather than routed through res.err: these are the missing-`pure`-bound
	// advisories (lyra-W018), which carry their own severity already.
	res.Diagnostics = append(res.Diagnostics, purityWarnings...)

	// What cannot work on the target the project names (lyra-E084, E085, W026): after
	// purity, whose walk it reruns, and only when there is a target to check against.
	res.Diagnostics = append(res.Diagnostics, checkTarget(res, units, tt)...)

	// Use-after-move also runs after typechecking: it needs the TypeTable to tell
	// which values are managed (only those are actually consumed by an `own`
	// parameter).
	res.Diagnostics = append(res.Diagnostics, checker.CheckUseAfterMove(program, symTable, tt, res.MethodTable)...)

	// A `let … else` whose else branch can fall through (lyra-E074). After typechecking
	// because `panic(…)` is recognised by its recorded `never` type rather than by name.
	// Two later passes depend on this rule — CheckUseAfterMove and CheckMustRelease both
	// discard a let-else's else-block effects as unreachable — so it is stated here,
	// before them, rather than left to the backend check that still backs it up.
	res.Diagnostics = append(res.Diagnostics, checker.CheckLetElseDiverges(program, tt)...)

	// A function with a by-reference parameter used as a value (lyra-E082). After
	// typechecking because a referenced function's parameter modes come from its recorded
	// type; before the backend, which could not honour them through an indirect call.
	res.Diagnostics = append(res.Diagnostics, checker.CheckByRefFunctionValues(program, tt)...)

	// A by-reference argument into a box a mutable global holds (lyra-E091), or into any box for
	// a function returning a sequence (lyra-E092). After
	// typechecking because a callee's parameter modes come from its resolved declaration, and
	// because whether a path crosses a box comes from the types along it.
	res.Diagnostics = append(res.Diagnostics, checker.CheckGlobalBorrows(program, symTable, tt, res.MethodTable)...)

	// A large aggregate taken by a bare parameter, copied at every call (lyra-W031). Beside
	// E082 because it is the same question asked the other way: where `ref` would compile.
	res.Diagnostics = append(res.Diagnostics, checker.CheckLargeByValueParams(program, tt, tc.ByValueSize)...)

	// A `@must_release` resource dropped without its release call (lyra-W022). After
	// typechecking for the same reason use-after-move is: the binding's *settled* type
	// is what says whether it carries an obligation, and the callee resolution it uses
	// to tell a release from a borrow is the typechecker's.
	res.Diagnostics = append(res.Diagnostics, checker.CheckMustRelease(program, symTable, tt, res.MethodTable)...)

	// `[v; n]` whose slots share one mutable value (lyra-W019). After typechecking
	// because the element's *settled* type is the question: under a `[][]rune`
	// annotation the inner `[' '; WIDTH]` infers as a fixed `[WIDTH]rune` and only
	// propagation widens it to the `[]rune` that actually aliases, so the check has to
	// read the TypeTable rather than inference's first answer.
	res.Diagnostics = append(res.Diagnostics, checker.CheckArrayRepeatAliasing(program, symTable, tt)...)

	// Value-range analysis (integer overflow / constant comparisons) also runs
	// after typechecking — it reads the TypeTable for each expression's width and
	// signedness. It also returns the safety table the backend uses to elide
	// provably-unnecessary overflow traps.
	rangeDiags, rangeSafety := checker.CheckIntegerRanges(program, tt)
	res.Diagnostics = append(res.Diagnostics, rangeDiags...)
	res.RangeSafety = rangeSafety
	res.Links = collectLinks(program)
	res.Packages = collectPackages(program)

	// Ownership analysis (retain/release-temp decisions for managed values) runs
	// after typechecking — it reads the TypeTable to identify managed types. It
	// produces no diagnostics; the backend consumes the table.
	//
	// **It does not run on a program that already has errors**, and that is a soundness
	// rule rather than a saving. `ownership.go` states the invariant it rests on — "a
	// recursive type's cycle must pass through a `shared` field (lyra-E014), which is
	// managed, so the recursion returns before re-entering the cycle" — and a program
	// `lyra-E014` has just refused is precisely one where that does not hold. Running it
	// anyway walked the cycle forever and took the process down with it, so the
	// diagnostic that had already been produced was never printed: the compiler reported
	// a stack overflow where it had the right answer in hand (09/23).
	//
	// The passes below still run: they produce diagnostics, and a program with one error
	// should report the rest of them. Only the ownership tables are skipped, and their
	// only consumer is the backend, which never runs on a failing program.
	ownershipIsSound := !res.HasErrors()
	if ownershipIsSound {
		res.Ownership = ownership.Analyze(program, symTable, tt, res.MethodTable)
	}
	// Close the instantiation set *before* the per-specialization ownership pass below,
	// not after: a specialization discovered later would have no table of its own and
	// would fall back to the program-wide one, which is analyzed generically — where a
	// type variable is not managed, so a `t = string` body would emit neither retains nor
	// releases. See instantiations.go.
	res.Diagnostics = append(res.Diagnostics, closeInstantiations(res, tc)...)
	// …and once more per generic instantiation, with that instantiation's type
	// arguments substituted (see OwnershipBySpec).
	//
	// Over `Concrete()` rather than `All()`: a template — a call inside a generic body,
	// whose bindings are the enclosing body's own type variables — is not a
	// specialization and is never emitted, so analyzing it would key a table under a name
	// nothing looks up, at types that are not real.
	res.OwnershipBySpec = map[string]*ownership.Table{}
	for _, inst := range res.Instantiations.Concrete() {
		if !ownershipIsSound {
			break
		}
		res.OwnershipBySpec[inst.Key()] = ownership.AnalyzeLambda(inst.Func, symTable, tt, inst.Subst, res.MethodTable)
	}
	// …and once per trait-method specialization. `Analyze` above walks top-level
	// declarations, which impl methods are not — they hang off a TraitImplStmt — so
	// before this a method body was analyzed by nothing at all, and a `string` inside one
	// was neither retained nor released. A method is analyzed the same way a generic
	// function is, per binding set: whether a value is reference-counted is a property of
	// the type *argument*, so the answer at `t = string` is not the answer at `t = i64`.
	res.OwnershipByMethod = map[string]*ownership.Table{}
	for _, r := range res.MethodTable.Specializations() {
		if !ownershipIsSound {
			break
		}
		lam, err := r.Lambda()
		if err != nil {
			// A method with no declared signature cannot be given one here. The
			// backend reports it when the call is lowered, with the location.
			continue
		}
		res.OwnershipByMethod[r.SpecKey()] = ownership.AnalyzeLambda(lam, symTable, tt, r.Bindings, res.MethodTable)
	}

	// Writing to a captured binding cannot reach the enclosing one (captures are
	// by value), so it is rejected rather than silently dropped. (The captures
	// table itself is built earlier, before purity — see above.)
	res.Diagnostics = append(res.Diagnostics, checker.CheckCapturedAssignment(program, res.Captures, tt)...)

	// Post-typecheck checker passes that already return diag.Diagnostic (they
	// carry their own severity and Unnecessary/Deprecated tags).
	res.Diagnostics = append(res.Diagnostics, checker.CheckUnreachableCode(program)...)

	// A statement beginning with `-`, `(` or `[` that meant to continue the line above
	// (lyra-W023, lyra-W024). Purely a shape question, so it needs no types and runs
	// beside the other AST passes.
	res.Diagnostics = append(res.Diagnostics, checker.CheckContinuationLines(program)...)
	// `pub` on a binding inside a function (lyra-E081) — a shape question too, and the
	// modifier was collected and then ignored until this asked about it.
	res.Diagnostics = append(res.Diagnostics, checker.CheckPubOnLocalBindings(program)...)
	res.Diagnostics = append(res.Diagnostics, checker.CheckUnusedVariables(program)...)
	// The UFCS map comes from the typechecker: a method-style call into another module
	// never writes that module's name, so the syntactic check cannot see the use.
	res.Diagnostics = append(res.Diagnostics, checker.CheckUnusedImports(program, checker.ImportUse{
		Modules: tc.UFCSModules(),
		Names: mergeNameUses(mergeNameUses(mergeNameUses(mergeNameUses(mergeNameUses(tc.DispatchedTraits(), aliasedConstructorUses),
			aliasedTraitUses), tc.AliasedTypeUses()), qualifiedUses), mergeNameUses(tc.ConstructorTypeUses(), tc.UFCSReceiverTypes())),
		Callees: tc.UFCSCallees(),
		Exports: func(file, name string) []string {
			return typechecker.UFCSReachableExporters(symTable, file, name)
		},
	})...)
	res.Diagnostics = append(res.Diagnostics, checker.CheckUnusedParameters(program)...)
	res.Diagnostics = append(res.Diagnostics, checker.CheckTypeNames(program)...)
	res.Diagnostics = append(res.Diagnostics, checker.CheckInertBorrowModifiers(program)...)

	// Shadowing is a warning and carries the prior declaration as related info.
	for _, sw := range checker.CheckShadowing(program, symTable) {
		d := diag.Diagnostic{
			Severity: diag.SeverityWarning,
			Code:     sw.Code,
			Location: sw.Location,
			Message:  sw.Message,
		}
		if sw.OriginalLocation.StartLine > 0 {
			d.RelatedInformation = []diag.RelatedInformation{{
				Location: sw.OriginalLocation,
				Message:  "previously declared here",
			}}
		}
		res.Diagnostics = append(res.Diagnostics, d)
	}

	// Type errors are appended last (matching the previous LSP ordering). They
	// carry their own severity, tags, and related information.
	for _, te := range typeErrors {
		res.Diagnostics = append(res.Diagnostics, te.Diagnostic())
	}
	res.Diagnostics = holdBackAfterSyntaxErrors(res.Diagnostics, parseDiagnostics, broken)

	return res
}

// err appends an error-severity diagnostic.
func (r *Result) err(loc ast.Location, code, msg string) {
	r.Diagnostics = append(r.Diagnostics, diag.Diagnostic{
		Severity: diag.SeverityError,
		Code:     code,
		Location: loc,
		Message:  msg,
	})
}

// nodeLocation converts a tree-sitter node's 0-based span to a 1-based
// ast.Location.
func nodeLocation(node *sitter.Node) ast.Location {
	start := node.StartPosition()
	end := node.EndPosition()
	return ast.Location{
		StartLine: int(start.Row) + 1,
		StartCol:  int(start.Column) + 1,
		EndLine:   int(end.Row) + 1,
		EndCol:    int(end.Column) + 1,
	}
}

// stampFile records which file a batch of diagnostics came from. Only diagnostics
// that do not already name one are stamped, so a resolver diagnostic (which knows its
// own file, and may be about a *different* file than the one being analyzed) keeps it.
func stampFile(diags []diag.Diagnostic, file string) {
	if file == "" {
		return
	}
	for i := range diags {
		if diags[i].File == "" {
			diags[i].File = file
		}
	}
}

// preludeOf reports which unit, if any, is the prelude. The driver takes it from the
// units it was handed rather than from a constant, so a caller that resolved without a
// prelude gets no prelude behaviour — the two cannot disagree.
func preludeOf(units []modules.Unit) string {
	for _, u := range units {
		if u.Path == modules.PreludeModule {
			return u.Path
		}
	}
	return ""
}

// shadowReason says *why* a declaration shadows rather than overloads, as a clause to
// append to either warning — or "" when there is nothing useful to add.
//
// **It is the question the reader now has.** Two functions of one name on different
// receivers are an overload and warn about nothing (09/21), so an author who has seen that
// work and then meets this warning is owed the difference: either the two dispatch on the
// same type, or the new one has no receiver to dispatch on at all. Without that, "it
// shadows" reads as "overloading did not work this time" with no hint as to what would.
//
// A shadowed *type* or *binding* gets no clause: there is no receiver in either, so there
// was never an overload to be had and naming one would only confuse.
func shadowReason(symTable *symbols.SymbolTable, name string, loc ast.Location) string {
	mine, ok := symTable.LookupFunctionFrom(name, loc)
	if !ok {
		return ""
	}
	head, hasReceiver := receiverHead(mine)
	if !hasReceiver {
		return ", since it takes no `self` receiver and so cannot be told apart by one"
	}
	for _, other := range symTable.FunctionsNamed(name) {
		if other == mine {
			continue
		}
		if theirs, ok := receiverHead(other); ok && theirs == head {
			return fmt.Sprintf(", since both take a `%s` receiver and so are one name rather"+
				" than two overloads", head)
		}
	}
	return ""
}

// overloadsRatherThanShadows reports whether the declaration at `loc` takes a name that
// already exists **on a different receiver** — which is an overload, not a shadow.
//
// Both warnings say "this declaration wins", and for an overload that is simply untrue:
// `join` on a `string` beside the prelude's on a `[]t` leaves both callable, each chosen
// by what it is called on, and `std.path` and `std.collections.Set` are built on exactly
// that (09/21). Warning there is the failure mode this project treats as worst — a
// diagnostic that fires on correct code, teaching the reader to stop reading them.
//
// A name that arrives without a receiver, or on the *same* receiver head, is a real
// shadow and still warns: only one of those two can be called.
func overloadsRatherThanShadows(symTable *symbols.SymbolTable, name string, loc ast.Location) bool {
	mine, ok := symTable.LookupFunctionFrom(name, loc)
	if !ok {
		return false
	}
	head, ok := receiverHead(mine)
	if !ok {
		return false
	}
	others := symTable.FunctionsNamed(name)
	if len(others) < 2 {
		return false
	}
	for _, other := range others {
		if other == mine {
			continue
		}
		theirs, ok := receiverHead(other)
		if !ok || theirs == head {
			return false
		}
	}
	return true
}

// receiverHead is the type head a function dispatches on, and whether it has one.
func receiverHead(fn *ast.LambdaExpr) (string, bool) {
	recv, ok := ast.ReceiverParam(fn)
	if !ok {
		return "", false
	}
	return types.HeadName(recv.Type)
}

// shadowWarnings turns each user declaration that took a name reaching it from elsewhere
// into a warning. A warning rather than an error, for both sources: the prelude is
// implicitly in scope, so rejecting a clash would make every name it exports permanently
// unusable and adding one later would break programs that never mentioned it — and an
// *imported* name is the same bargain made deliberately, so punishing it harder than the
// implicit case is backwards.
//
// **Neither message offers a qualifier, and the import one used to.** It said "reach the
// imported one as `io.read_file`", which never worked: only a bare `import lib` binds a
// namespace, and this warning now fires only for a *selective* import, which binds none
// (before the 09/15 fix it also fired for names nobody had imported, where the advice was
// doubly wrong). What does work is renaming the declaration, or bringing the import in
// under another name — the same escape the import-clash error offers.
func shadowWarnings(symTable *symbols.SymbolTable) []diag.Diagnostic {
	if symTable == nil {
		return nil
	}
	out := make([]diag.Diagnostic, 0, len(symTable.Shadowed))
	for _, s := range symTable.Shadowed {
		if overloadsRatherThanShadows(symTable, s.Name, s.Loc) {
			continue
		}
		why := shadowReason(symTable, s.Name, s.Loc)
		d := diag.Diagnostic{
			Location: s.Loc,
			Severity: diag.SeverityWarning,
			Code:     diag.CodePreludeShadowed,
			Message: fmt.Sprintf(
				"%s takes the prelude's name: inside this module %s now means this declaration and"+
					" the prelude's is out of reach%s. Rename it if that was not intended;"+
					" a module that does not declare or import this name still gets the prelude's",
				s.Name, s.Name, why),
		}
		if s.Source != "" {
			d.Code = diag.CodeImportShadowed
			d.Message = fmt.Sprintf(
				"%s takes the name imported from module %q: inside this module %s now means this"+
					" declaration%s. Rename it, or import the other under another name"+
					" (`import %s.{ %s as … }`)",
				s.Name, s.Source, s.Name, why, s.Source, s.Name)
		}
		out = append(out, d)
	}
	return out
}

// constructorShadowWarnings is shadowWarnings for a **constructor**: `import owner.{ OfMap }`
// beside this module's own `data Tool = … | OfMap`. Every `OfMap` here is the module's own,
// so the import does nothing — and it said nothing, because a constructor is not a name the
// symbol table maps (symbols.DeclaringDataType), so the declaration never reached
// `Shadowed` the way a struct, trait or function taking an imported name does (10/13, Vega's
// `commands.MapShapes` against the map editor's tool of that name). The same warning, at
// the declaration. A constructor cannot be imported under an alias, so the advice is only
// to rename.
func constructorShadowWarnings(program *ast.Program, st *symbols.SymbolTable) []diag.Diagnostic {
	if program == nil || st == nil {
		return nil
	}
	var out []diag.Diagnostic
	for _, node := range program.Statements {
		imp, ok := node.(*ast.ImportStmt)
		if !ok || imp.Alias != "" || len(imp.Members) == 0 {
			continue
		}
		module := st.ModuleOfFile[imp.GetLocation().File]
		source := joinModulePath(imp.Path)
		for _, m := range imp.Members {
			if m.Alias != "" || st.ModuleDeclares(source, m.Name) {
				continue // aliased, or not a constructor where it comes from
			}
			own, ok := ownConstructor(st, module, m.Name)
			if !ok {
				continue
			}
			out = append(out, diag.Diagnostic{
				Location: own.GetLocation(),
				Severity: diag.SeverityWarning,
				Code:     diag.CodeImportShadowed,
				Message: fmt.Sprintf(
					"%s takes the name imported from module %q: inside this module %s now means"+
						" this declaration's constructor, and the import does nothing. Rename one"+
						" — a constructor cannot be imported under another name",
					m.Name, source, m.Name),
				RelatedInformation: []diag.RelatedInformation{{
					Location: m.Location,
					Message:  fmt.Sprintf("%s imported from %s here", m.Name, source),
				}},
			})
		}
	}
	return out
}

// ownConstructor is the data type in module that declares a constructor named name.
func ownConstructor(st *symbols.SymbolTable, module, name string) (*ast.TypeDeclStmt, bool) {
	return st.DataTypeWithConstructorIn(module, name)
}

// collectPackages is the union of every `@link`'s `pkg:`, sorted and deduplicated —
// collectLinks' twin for where the libraries are rather than which.
func collectPackages(program *ast.Program) []string {
	if program == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, stmt := range program.Statements {
		var pkgs []string
		switch decl := stmt.(type) {
		case *ast.ExternDeclStmt:
			pkgs = decl.Packages
		case *ast.ModuleDeclStmt:
			pkgs = decl.Packages
		}
		for _, p := range pkgs {
			if p != "" {
				seen[p] = true
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// collectLinks is the union of every `@link` in the program — on a module header or on
// an individual `extern` — sorted and deduplicated.
//
// A flat set rather than an ordered list: link order matters for static archives, and if a
// real case ever needs it, that is evidence the set is the wrong shape rather than a reason
// to preserve source order — which would make the link line depend on which module happened
// to be walked first.
func collectLinks(program *ast.Program) []string {
	if program == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, stmt := range program.Statements {
		// **Both sources, unioned.** A module header's `@link` covers every extern below
		// it, which is what a binding module wants; a per-extern `@link` still works and
		// is what a lone extern in a module-less program has. Neither supersedes the
		// other, and the set is deduplicated anyway.
		switch decl := stmt.(type) {
		case *ast.ExternDeclStmt:
			for _, lib := range decl.Links {
				if lib != "" {
					seen[lib] = true
				}
			}
		case *ast.ModuleDeclStmt:
			for _, lib := range decl.Links {
				if lib != "" {
					seen[lib] = true
				}
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	libs := make([]string, 0, len(seen))
	for lib := range seen {
		libs = append(libs, lib)
	}
	sort.Strings(libs)
	return libs
}

// checkTarget reads the entry file's `lyra.toml` into res.Target and reports what the
// program's own code — every file but the standard library's and the bindings' — does
// that the target cannot run. A `lyra.toml` it cannot read is lyra-E086, at the top of
// the entry file: the project file is not a source file the editor shows diagnostics for.
func checkTarget(res *Result, units []modules.Unit, tt *typetable.TypeTable) []diag.Diagnostic {
	entry := units[len(units)-1]
	tgt, problem := target.ForFile(entry.File)
	res.Target = tgt
	if problem != nil {
		where := problem.Path
		if problem.Line > 0 {
			where = fmt.Sprintf("%s:%d", problem.Path, problem.Line)
		}
		return []diag.Diagnostic{{
			Location: ast.Location{File: entry.File, StartLine: 1, StartCol: 1, EndLine: 1, EndCol: 1},
			Severity: diag.SeverityError,
			Code:     diag.CodeProjectConfig,
			Message:  fmt.Sprintf("%s: %s", where, problem.Message),
		}}
	}
	library := map[string]bool{}
	for _, u := range units {
		if strings.HasPrefix(u.Path, "std.") || strings.HasPrefix(u.Path, "bindings.") || u.Path == "std" {
			library[u.File] = true
		}
	}
	inScope := func(file string) bool { return !library[file] && file != fixedImplsFile }
	interrupts := checker.CheckInterruptHandlers(res.Program, tgt, inScope)
	return append(interrupts, checker.CheckTarget(res.Program, res.SymbolTable, res.ScopeTable, tt, res.MethodTable, res.Captures, tgt, inScope)...)
}

// joinModulePath renders an import's dotted module path ("util.math"), the key the symbol
// table holds a module's scope under.
func joinModulePath(path []ast.ModuleName) string {
	parts := make([]string, len(path))
	for i, p := range path {
		parts[i] = p.Name
	}
	return strings.Join(parts, ".")
}

// mergeNameUses is the union of two per-file sets of declared names a file used without
// writing them as a reference — a trait reached by dispatch, a constructor written under its
// alias — each of which counts its import as used.
func mergeNameUses(a, b map[string]map[string]bool) map[string]map[string]bool {
	if len(b) == 0 {
		return a
	}
	out := map[string]map[string]bool{}
	for _, m := range []map[string]map[string]bool{a, b} {
		for file, names := range m {
			if out[file] == nil {
				out[file] = map[string]bool{}
			}
			for n := range names {
				out[file][n] = true
			}
		}
	}
	return out
}
