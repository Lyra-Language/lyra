package typechecker

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Lyra-Language/lyra/pkg/ast"
	"github.com/Lyra-Language/lyra/pkg/ast/symbols"
	"github.com/Lyra-Language/lyra/pkg/types"
)

// UFCS — method syntax for a free function. `m.unwrap_or(0)` resolves to the free
// function `unwrap_or(m, 0)` when that function opts in by **naming its first parameter
// `self`**. Every other function stays call-only, so adding a helper to a module cannot
// change what `x.f()` means elsewhere in it.
//
// **A matching call is rewritten in place** (desugarUFCSCall): the receiver becomes
// Arguments[0] and the callee becomes an ordinary identifier, so everything after this
// point — generic solving, purity, ownership, captures, the backend — sees a direct call
// and needs no notion of UFCS at all.
//
// That rewrite is the load-bearing decision, not a shortcut. The alternative, keeping the
// member shape and teaching each consumer about an implicit receiver, has a failure mode
// with no diagnostic: the purity pass indexes arguments *positionally* against the
// declaration's parameters (`callableParams`, `checker/purity.go`), so a receiver sitting
// outside Arguments shifts every index by one and each callback is checked against the
// declared bound of the parameter to its right — and a function-typed argument satisfies
// the wrong function-typed parameter quietly. Trait methods, whose receiver genuinely is
// implicit, pay exactly that tax through `methodArgumentAt`. Desugaring means arguments
// and parameters line up by construction.
//
// Mutating a call mid-check has precedent: applyDefaultArguments fills omitted trailing
// arguments from the declaration for the same reason — so that the checker and the backend
// both see a call that passes everything explicitly. This is that move at the front of the
// list, and it is structurally idempotent: once Function is an IdentifierExpr, this rung is
// never reached for that node again.
type ufcsResult int

const (
	// ufcsNoMatch: not a UFCS call. The caller tries the next rung.
	ufcsNoMatch ufcsResult = iota
	// ufcsMatch: the returned function is the callee.
	ufcsMatch
	// ufcsRefused: it *is* a UFCS call and it is rejected, with the diagnostic already
	// reported. The caller must not fall through, or a second, worse error follows.
	ufcsRefused
)

// ufcsCandidate resolves methodName against the free functions the calling file can see,
// and reports whether it may be called on a receiver of objType.
func (tc *TypeChecker) ufcsCandidate(objType types.Type, methodName string, member *ast.MemberExpr, call *ast.FunctionCallExpr) (*ast.LambdaExpr, ufcsResult) {
	loc := member.GetLocation()
	// Every declaration of the name this file can reach, narrowed to the ones that accept
	// this receiver — not the one the name's key happens to resolve to. See ufcsFunction.
	fn, res := tc.ufcsFunction(methodName, objType, member, loc)
	if res != ufcsMatch {
		return nil, res
	}
	recv, ok := ufcsReceiverParam(fn)
	if !ok {
		return nil, ufcsNoMatch
	}
	// An `own` receiver is refused rather than supported: `own` *transfers*, and the
	// receiver syntax hides the transfer at the call site. Use-after-move (lyra-E019)
	// catches a later read either way, so this is about the move staying legible —
	// which is the same reason this language makes costs visible elsewhere.
	if paramOwnsArgument(recv.TypeModifier) {
		rest := ""
		if len(call.Arguments) > 0 {
			rest = ", …"
		}
		tc.addError(loc, SeverityError,
			"%s takes an `own` receiver, so it cannot be called method-style — write %s(%s%s) so the move is visible",
			methodName, methodName, exprText(member.Object), rest)
		return nil, ufcsRefused
	}
	tc.noteUFCSModule(fn, recv, loc, member.Property.GetLocation())
	tc.noteResolvedCallee(call, fn)
	return fn, ufcsMatch
}

// callViaUFCS runs the UFCS rung: resolve methodName against the free functions the
// calling file can see and, on a match, rewrite the call and check it as the direct call
// it now is. The second result is false only when nothing matched — the caller's cue to
// try its next rung — so a refusal, whose diagnostic is already reported, does not fall
// through into a second and worse one.
//
// Checked against the *declaration*, not a signature: a generic callee's type variables
// are free until this call's arguments solve them, and solving is also what records the
// specialization the backend emits. With the receiver prepended, a `Maybe<i64>` receiver
// binds `t` exactly as it does when the call is written `map(m, f)`.
func (tc *TypeChecker) callViaUFCS(objType types.Type, methodName string, member *ast.MemberExpr, call *ast.FunctionCallExpr, pinReceiver func()) (types.Type, bool) {
	fn, res := tc.ufcsCandidate(objType, methodName, member, call)
	switch res {
	case ufcsNoMatch:
		return nil, false
	case ufcsRefused:
		return nil, true
	}
	// **An untyped literal receiver is settled here or not at all**, and which it is turns
	// on the candidate. Against a concrete `self` — the prelude's `(2.5).to_fixed(4)` — the
	// literal has to be its default width before the argument is checked, exactly as it
	// always was. Against a `self` mentioning a type variable, settling it *is* the bug:
	// the receiver becomes argument 0 below, and a call solves its variables from every
	// argument at once, so a receiver pinned to `i64` bound `t` before `w: u8` was
	// consulted and the call reported "cannot infer type variable t". Left untyped it
	// adopts what the other arguments bind, and falls back to its default only if nothing
	// does — the rule an untyped literal argument has followed since 08/22, now reaching
	// the one operand that was exempt from it.
	if recv, ok := ufcsReceiverParam(fn); !ok || !receiverIsGeneric(recv) {
		pinReceiver()
	}
	tc.desugarUFCSCall(member, call, fn)
	// The same E011 check the bare-call path makes, because this *is* the bare call now —
	// and the rung a reader would assume shares it. It did not: `unsafe` on a free
	// function was enforced at `data(xs)` and silently not at `xs.data()`, so the method
	// spelling of the standard library's own FFI helpers was the way around the keyword.
	// Latent since UFCS landed, and invisible until the first unsafe function with a
	// `self` receiver (`std.ffi`'s `data`) — hazard 8, in a resolution ladder rather than
	// a switch.
	tc.requireUnsafeCall(methodName, fn, call)
	return tc.inferLambdaCall(methodName, fn, call), true
}

// ufcsFunction picks the declaration a receiver of objType calls, from **every**
// declaration of methodName the calling file can reach.
//
// The obvious implementation — resolve the name to one declaration, then ask whether that
// one takes this receiver — is wrong, and wrong in a way that removes methods without
// saying so. A name resolves through a single key, and the candidates for a method call
// can be in different modules: when the prelude gained a `map` for `Result`, it took the
// bare key, `std.maybe`'s `map` for `Maybe` moved to a module-qualified one, and every
// `m.map(f)` in every program began reporting "member access on non-struct type
// Maybe<i64>" (08/04). Nothing was ambiguous and nothing was shadowed in the sense the
// reader would recognise; one lookup simply could not see the other declaration.
//
// So candidates are gathered by name (`FunctionsNamed`) and filtered by the three things
// that actually decide the call:
//
//   - it must **take a receiver** — the `self` opt-in, or it is call-only;
//   - it must be **reachable** — the file's own module and the prelude need no import,
//     anything else must be named in this file's imports, so what a file may call stays a
//     property of its own import list;
//   - it must **accept this receiver** — `receiverAccepts`, the predicate overload
//     resolution and trait dispatch both use.
//
// A candidate failing any of these is not an error here: the call falls through to "has no
// method", whose hint names the near-miss (`ufcsHint`).
//
// **A local declaration wins a tie**, then **the import list breaks one**. Two reachable
// candidates accepting one receiver is otherwise ambiguous, and the module doing the
// asking is the one whose intent is least in doubt — the same rule the scope chain applies
// everywhere else. Failing that, a file that wrote `import a.{ squish }` has said which
// `squish` it means as plainly as it can, and that is the fix the ambiguity message asks
// for; until 09/22 writing it changed nothing, because the list was consulted for bare
// names and ignored here. A tie that survives both is reported rather than broken
// arbitrarily, since the alternative is a call whose meaning depends on which module the
// resolver happened to visit first.
//
// The list **breaks** ties and does not **gate** calls: leaving a method out of it is not
// an error, so `import std.collections.{ parse_args }` still admits `args.value(…)`.
// Gating was measured and rejected (todo.md, 09/22) — it costs an accessor-heavy API a
// bare-name import per accessor, and names like `day` and `value` then shadow the locals
// they are usually assigned to.
func (tc *TypeChecker) ufcsFunction(methodName string, objType types.Type, member *ast.MemberExpr, loc ast.Location) (*ast.LambdaExpr, ufcsResult) {
	var matches []*ast.LambdaExpr
	for _, fn := range tc.symTable.FunctionsNamed(methodName) {
		if _, isReceiver := ufcsReceiverParam(fn); !isReceiver {
			continue
		}
		if !tc.ufcsImported(methodName, fn, loc) {
			continue
		}
		if !receiverAcceptsValue(tc.symTable, fn, member.Object, objType) {
			continue
		}
		matches = append(matches, fn)
	}
	// Concrete before generic, as overload resolution ranks (preferConcrete).
	matches = preferConcrete(matches)
	switch len(matches) {
	case 0:
		return nil, ufcsNoMatch
	case 1:
		return matches[0], ufcsMatch
	}
	if local := tc.localCandidate(matches, loc); local != nil {
		return local, ufcsMatch
	}
	if named := tc.importedCandidate(methodName, matches, loc); named != nil {
		return named, ufcsMatch
	}
	tc.addError(member.GetLocation(), SeverityError,
		"%s.%s is ambiguous: %s each define a %s taking this receiver — %s, or name the one you mean through its module, e.g. `%s.%s(%s, …)`",
		exprText(member.Object), methodName, tc.modulesOf(matches), methodName,
		tc.importAdvice(methodName, matches, loc),
		tc.namespaceHint(matches, loc), methodName, exprText(member.Object))
	return nil, ufcsRefused
}

// namespaceHint picks a module qualifier the reader can actually write, for the ambiguity
// message: the namespace one of the candidates is imported under. The prelude has none —
// it is reachable precisely because nothing names it — so a candidate from there can never
// supply the hint, and one that is imported always can.
func (tc *TypeChecker) namespaceHint(matches []*ast.LambdaExpr, loc ast.Location) string {
	for _, fn := range matches {
		module := tc.symTable.ModuleOfFile[fn.GetLocation().File]
		if module == "" || module == tc.symTable.PreludeModule {
			continue
		}
		for _, imp := range tc.symTable.ImportsFor(loc.File) {
			if imp.Path == module && imp.IsNamespace() {
				return imp.Alias
			}
		}
		if idx := strings.LastIndex(module, "."); idx >= 0 {
			return module[idx+1:]
		}
		return module
	}
	return "module"
}

// localCandidate returns the one candidate declared in the asking file's own module, when
// exactly one is — the tiebreak ufcsFunction describes.
func (tc *TypeChecker) localCandidate(matches []*ast.LambdaExpr, loc ast.Location) *ast.LambdaExpr {
	asking := tc.symTable.ModuleOfFile[loc.File]
	var found *ast.LambdaExpr
	for _, fn := range matches {
		if tc.symTable.ModuleOfFile[fn.GetLocation().File] != asking {
			continue
		}
		if found != nil {
			return nil // two in one module: registration would have refused this
		}
		found = fn
	}
	return found
}

// importAdvice is the first half of the ambiguity message: the fix to reach for before
// qualifying every call.
//
// It is only offered when the file names *none* of the candidates. Having named one, the
// reader has already used the tiebreak and it did not settle this — they named two — so
// advising the thing they did would read as the compiler not having looked.
func (tc *TypeChecker) importAdvice(name string, matches []*ast.LambdaExpr, loc ast.Location) string {
	var module string
	for _, fn := range matches {
		declared := tc.symTable.ModuleOfFile[fn.GetLocation().File]
		for _, imp := range tc.symTable.ImportsFor(loc.File) {
			if imp.Path != declared || imp.IsNamespace() {
				continue
			}
			if _, listed := imp.Members[name]; listed {
				return "drop the one you do not mean from its import"
			}
		}
		// The prelude is reachable because nothing names it, so it cannot be the
		// module to import from; any other candidate can.
		if module == "" && declared != "" && declared != tc.symTable.PreludeModule {
			module = declared
		}
	}
	if module == "" {
		return "name the one you mean through its module"
	}
	return fmt.Sprintf("import the one you mean by name (`import %s.{ %s }`)", module, name)
}

// importedCandidate returns the one candidate whose module this file imports *by this
// name*, when exactly one is — the second tiebreak ufcsFunction describes.
//
// A namespace import names no members, so it picks nothing here: `import a` says which
// module, not which function, and both candidates may be reachable through one. That is
// also why this cannot be the reachability rule itself — see ufcsImportedIn.
//
// Two imports naming the same method from different modules is not resolved: the file has
// asked for both, which is the ambiguity rather than an answer to it. It is already
// lyra-W016 at the second import.
func (tc *TypeChecker) importedCandidate(name string, matches []*ast.LambdaExpr, loc ast.Location) *ast.LambdaExpr {
	imports := tc.symTable.ImportsFor(loc.File)
	var found *ast.LambdaExpr
	for _, fn := range matches {
		module := tc.symTable.ModuleOfFile[fn.GetLocation().File]
		named := false
		for _, imp := range imports {
			if imp.Path != module || imp.IsNamespace() {
				continue
			}
			if _, listed := imp.Members[name]; listed {
				named = true
				break
			}
		}
		if !named {
			continue
		}
		if found != nil {
			return nil
		}
		found = fn
	}
	return found
}

// modulesOf names the modules a set of candidates was declared in, for the ambiguity
// message. The entry module has no path to print, so it is named for what it is.
func (tc *TypeChecker) modulesOf(matches []*ast.LambdaExpr) string {
	names := make([]string, 0, len(matches))
	for _, fn := range matches {
		module := tc.symTable.ModuleOfFile[fn.GetLocation().File]
		if module == "" {
			module = "this file"
		}
		names = append(names, module)
	}
	sort.Strings(names)
	return strings.Join(names, " and ")
}

// noteUFCSModule records that the file at loc reached fn's module through a UFCS call,
// so the unused-import check does not advise deleting the import that permitted it.
// Only a cross-module call is recorded: a file's own module and the prelude are reachable
// with no import, so neither can be the reason one exists.
func (tc *TypeChecker) noteUFCSModule(fn *ast.LambdaExpr, recv *ast.Parameter, loc, calleeLoc ast.Location) {
	callee := tc.symTable.ModuleOfFile[fn.GetLocation().File]
	if callee == "" || callee == tc.symTable.ModuleOfFile[loc.File] || callee == tc.symTable.PreludeModule {
		return
	}
	if tc.ufcsModules == nil {
		tc.ufcsModules = map[string]map[string]bool{}
	}
	if tc.ufcsModules[loc.File] == nil {
		tc.ufcsModules[loc.File] = map[string]bool{}
	}
	tc.ufcsModules[loc.File][callee] = true
	// **And the receiver's type, by name**: the type whose methods this file calls is what
	// an import listing it is there for. `import path.{ Reach }` beside nothing but
	// `r.reaches(m, h)` lists the one name that brings `path` into reach, and its methods
	// are its whole use — so it is used, and the warning said "never used" until 12/09,
	// advising a deletion that turns every one of those calls into lyra-E001. Keyed by name
	// (bare and as written) like a dispatched trait, so only that member is spared.
	if recv != nil && recv.Type != nil {
		if tc.ufcsRecvTypes == nil {
			tc.ufcsRecvTypes = map[string]map[string]bool{}
		}
		names := tc.ufcsRecvTypes[loc.File]
		if names == nil {
			names = map[string]bool{}
			tc.ufcsRecvTypes[loc.File] = names
		}
		written := map[string]bool{}
		types.CollectTypeNames(recv.Type, written)
		for n := range written {
			names[n] = true
			if i := strings.LastIndex(n, "."); i >= 0 {
				names[n[i+1:]] = true
			}
		}
	}
	// **And where the call was written**, which is a different question the same fact
	// answers. The module note above keeps the import alive; this says the *name* in the
	// import list did no work, because a method call finds it without one. The two have to
	// be separate: `import lib` is needed and `import lib.{ f }` lists a name that is not.
	//
	// A location rather than a name, because by the time the unused-import check walks the
	// tree a UFCS callee *is* an ordinary identifier — `desugarUFCSCall` synthesized it at
	// the method name's own position — and a name alone could not tell it from a bare use
	// of the same name elsewhere in the file. The span is what distinguishes them.
	if tc.ufcsCallees == nil {
		tc.ufcsCallees = map[string]map[ast.Location]bool{}
	}
	if tc.ufcsCallees[loc.File] == nil {
		tc.ufcsCallees[loc.File] = map[ast.Location]bool{}
	}
	tc.ufcsCallees[loc.File][calleeLoc] = true
}

// receiverIsGeneric reports whether a `self` parameter's declared type mentions a type
// variable — `self: t` and `self: Maybe<t>` do, `self: string` does not. It is the question
// "can this call still settle its receiver's type?", which is what decides whether an
// untyped literal receiver may be deferred.
func receiverIsGeneric(recv *ast.Parameter) bool {
	vars := map[string]bool{}
	collectTypeVars(recv.Type, vars)
	return len(vars) > 0
}

// ufcsReceiverParam returns the function's `self` parameter, and whether it has one.
//
// The name is the opt-in, and `self` is already the word for a receiver in a trait impl,
// so the language gains no second one.
//
// It defers to ast.ReceiverParam, which is the same question overload registration asks
// when deciding whether two same-named declarations may coexist. The two must agree:
// a pair admitted as an overload set that this rung then refused to treat as methods
// would be a name no call site could reach.
//
// **The test is on the declared parameter, never on whether the function has clauses.**
// A multi-clause function is a candidate like any other: its head must bind plain names
// (clauseScrutinee enforces that — the clauses do the destructuring), so it can name one
// `self`, and by the time a body is lowered the clauses are an ordinary match. Excluding
// them by `len(LambdaClauses) > 0` would have made membership depend on *when* this runs:
// desugarClauses consumes the clauses, so the same function would be a candidate after
// its declaration was checked and not before.
// receiverContext is the context a call of methodName at loc, wanted as `want`, passes on
// to its receiver, or nil when it passes none. There must be a declaration of the name this
// file can reach that takes a receiver, and every one of them must settle the same receiver
// type from `want`: its declared return unified with the context, its receiver substituted
// with what that solved, and nothing left open. A name with any other candidate keeps the
// barrier — its receiver may well be a different type from its result.
//
// A method returning the type its receiver takes — a builder's `node.with_class("x")` —
// passes the context on whole (10/21). **So does one whose return determines its receiver**
// (10/27): `flatten` is `([][]t) -> []t`, so `[…].flatten()` wanted as a `[]Node<Ev>` is a
// `[][]Node<Ev>`, and a generic leaf inside it (`text("a")`, a `Node<e>`) learns its `e`, as
// it did through `flatten([…])`. `flat_map`'s result names a variable its receiver does not
// (`u`), so the receiver is not settled and keeps the barrier — the chain the barrier was
// put up for.
func (tc *TypeChecker) receiverContext(methodName string, loc ast.Location, want types.Type) types.Type {
	var settled types.Type
	for _, fn := range tc.symTable.FunctionsNamed(methodName) {
		recv, isReceiver := ufcsReceiverParam(fn)
		if !isReceiver || !tc.ufcsImported(methodName, fn, loc) {
			continue
		}
		if fn.ReturnType.Type == nil || recv.Type == nil {
			return nil
		}
		var this types.Type
		if types.TypesEqual(recv.Type, fn.ReturnType.Type) {
			this = want
		} else {
			vars := make(map[string]bool, len(fn.GenericParams))
			for _, gp := range fn.GenericParams {
				vars[gp.Name] = true
			}
			bindings := map[string]types.Type{}
			if len(vars) == 0 || !unifyGenericTarget(fn.ReturnType.Type, want, vars, bindings) {
				return nil
			}
			this = substituteGenerics(recv.Type, bindings)
			if mentionsGenericParam(this, vars) {
				return nil
			}
		}
		if settled != nil && !types.TypesEqual(settled, this) {
			return nil
		}
		settled = this
	}
	return settled
}

func ufcsReceiverParam(fn *ast.LambdaExpr) (*ast.Parameter, bool) {
	return ast.ReceiverParam(fn)
}

// ufcsImported reports whether the file at loc may reach fn's module: its own module
// needs no import, the prelude is implicitly imported everywhere, and anything else must
// be named in the file's imports.
func (tc *TypeChecker) ufcsImported(name string, fn *ast.LambdaExpr, loc ast.Location) bool {
	return ufcsImportedIn(tc.symTable, name, fn, loc)
}

func ufcsImportedIn(symTable *symbols.SymbolTable, name string, fn *ast.LambdaExpr, loc ast.Location) bool {
	callee := symTable.ModuleOfFile[fn.GetLocation().File]
	if callee == symTable.ModuleOfFile[loc.File] {
		return true
	}
	if symTable.PreludeModule != "" && callee == symTable.PreludeModule {
		return true
	}
	// **A module's private functions are not candidates here** (09/22). The test used to
	// be "does this file import that module", which admitted every function in it —
	// including the ones it deliberately did not export. A file writing
	// `import lib.{ here }` found `"x".trim()` ambiguous between the prelude's `trim` and
	// a `trim` that `lib` kept to itself, and that private function has no other spelling
	// from here at all: it cannot be called, only collided with.
	//
	// **The import list does not gate this**, decided 09/22 after measuring: requiring
	// `value` in the list to write `args.value(…)` costs 44 call sites here, most of them
	// accessors on types that cannot have public fields, and binds names like `day` in the
	// bare scope. It breaks *ties* instead — see importedCandidate.
	//
	// The name comes from the call site, never from the lambda: a lambda's own GetName is
	// not the name its binding gave it, the trap `instantiationDisc` documents.
	exported := false
	for _, module := range symTable.ExportingModules(name) {
		if module == callee {
			exported = true
			break
		}
	}
	if !exported {
		return false
	}
	for _, imp := range symTable.ImportsFor(loc.File) {
		if imp.Path == callee {
			return true
		}
	}
	return false
}

// UFCSReachableExporters lists the modules exporting name that a method-style call in
// file may reach: the file's own module, the prelude, and the modules it imports — the
// candidate set ufcsImportedIn admits, asked of a name rather than of a function.
//
// It is what the unused-import check's ambiguity guard asks (lyra-W004), and it has to be
// this set and not every exporter loaded. **The program is the entry's import graph**, so
// "does any module export it" answers differently for the same file under different
// entries: Vega's `import project.{ is_empty }` warned under `lyrac check problems.lyra`
// and went silent under `lyrac check vega.lyra`, whose graph happened to load
// `std.collections` and its `HashMap.is_empty` (10/02). A module the file does not import
// cannot tie with anything here, so it cannot make the list load-bearing.
func UFCSReachableExporters(symTable *symbols.SymbolTable, file, name string) []string {
	if symTable == nil {
		return nil
	}
	reachable := map[string]bool{symTable.ModuleOfFile[file]: true}
	if symTable.PreludeModule != "" {
		reachable[symTable.PreludeModule] = true
	}
	for _, imp := range symTable.ImportsFor(file) {
		reachable[imp.Path] = true
	}
	var out []string
	for _, module := range symTable.ExportingModules(name) {
		if reachable[module] {
			out = append(out, module)
		}
	}
	return out
}

// UFCSCallable reports whether fn may be called method-style on a receiver of objType
// from the file at loc.
//
// It is the same rule the UFCS rung applies, exported so the language server can offer
// exactly the calls that will compile. Two copies of "is this a method on that" would
// drift immediately, and the direction of the drift is the bad one: a completion list
// that suggests calls the checker then rejects.
//
// The `own` receiver is *not* rejected here. Refusing it is a diagnostic the checker
// owns, and a completion list that silently omits the function would leave the user with
// no way to learn why — the error naming the call form is the better teacher.
func UFCSCallable(symTable *symbols.SymbolTable, name string, fn *ast.LambdaExpr, objType types.Type, loc ast.Location) bool {
	_, ok := ufcsReceiverParam(fn)
	if !ok || symTable == nil || objType == nil {
		return false
	}
	if !ufcsImportedIn(symTable, name, fn, loc) {
		return false
	}
	return receiverAccepts(symTable, fn, objType)
}

// desugarUFCSCall rewrites `recv.f(a, b)` into `f(recv, a, b)`.
//
// The synthesized callee carries the *property's* location, not the whole member
// expression's, so a diagnostic about the callee underlines `f` and the editor's
// go-to-definition on it reaches the free function. The receiver keeps its own node and
// location, so an argument-type error about it points where the reader wrote it. The call
// node itself is untouched, which matters: instantiations are keyed by it.
//
// **The callee is given the function's signature**, which nothing else will do for it. A
// callee written bare is an expression the walk visits, so it picks up a type on the way
// past (`lambdaSignature`); this one is built here and never inferred, so its TypeTable
// entry was missing and every reader of that entry answered nothing. What the reader
// noticed was hover: `twice(a)` showed `twice: (i64) -> i64` and `a.twice()` showed an
// empty tooltip, so the *documented* spelling of the standard library was the one with no
// signature in the editor. The LSP had worked around it by falling back to the doc comment
// alone, which is the sort of fix that leaves the next reader of the table with the same
// hole (09/25).
func (tc *TypeChecker) desugarUFCSCall(
	member *ast.MemberExpr, call *ast.FunctionCallExpr, fn *ast.LambdaExpr,
) {
	callee := &ast.IdentifierExpr{Name: member.Property.Name, FromMethodCall: true}
	callee.Location = member.Property.GetLocation()
	if fn != nil {
		if sig := tc.lambdaSignature(fn); sig != nil {
			tc.typeTable.Set(callee, sig)
		}
	}
	call.Arguments = append([]ast.Expression{member.Object}, call.Arguments...)
	call.Function = callee
}

// ufcsHint explains a failed member call when a free function of that name does exist —
// the two near-misses worth naming, since "has no field or method" alone sends the reader
// looking for a method that was never going to be there.
func (tc *TypeChecker) ufcsHint(methodName string, recv types.Type, loc ast.Location) string {
	// **The fixed-array case is checked first, because it applies to both shapes and
	// is the only one that names an actual edit.** A fixed-array *binding* reaching a
	// `[]t` combinator is refused, and deliberately: the value already exists as a
	// stack `[N]T` while a `[]T` is a heap box, so widening it at a call would allocate
	// where nothing asked it to. (A `[…]` literal receiver is a `[]T` by spelling and never
	// reaches this hint; a `#[…]` one does, and gets the same edit.) Left to the branches
	// below, an overloaded name answers "map takes DynamicArray<t>, Maybe<t>, Result<t, e>",
	// which is true and still leaves the reader to work out what to change.
	if hint, ok := tc.fixedArrayHint(methodName, recv, loc); ok {
		return hint
	}
	// An overloaded name reaches here only when *no* member accepted the receiver, so
	// the useful thing to say is which receivers there are — the reader picked a real
	// method and applied it to the wrong type, and "has no method" alone reads as
	// though the name does not exist.
	if set, ok := tc.symTable.LookupOverloadsFrom(methodName, loc); ok {
		return fmt.Sprintf("; %s is overloaded on its receiver and takes %s",
			methodName, overloadReceiverTypes(set))
	}
	fn, ok := tc.symTable.LookupFunctionFrom(methodName, loc)
	if !ok {
		// Resolution is strict — a declaration in a module this file never imported, or
		// one reachable only through a namespace import, resolves to nothing from here.
		// The hint has to name it anyway, so the candidate is found by scanning the
		// declarations, the same set the UFCS rung itself considers.
		for _, candidate := range tc.symTable.FunctionsNamed(methodName) {
			if _, isRecv := ufcsReceiverParam(candidate); !isRecv {
				continue
			}
			if !tc.ufcsImported(methodName, candidate, loc) {
				return tc.unreachableReceiverHint(methodName, candidate)
			}
			fn, ok = candidate, true
			break
		}
		if !ok {
			return ""
		}
	}
	param, isReceiver := ufcsReceiverParam(fn)
	if !isReceiver {
		return fmt.Sprintf(
			"; %s is a free function — name its first parameter `self` to allow method syntax, or call %s(…)",
			methodName, methodName)
	}
	// Reachable because resolution's export rung answers for a module this file never
	// imported — which is exactly the case where naming the import is the hint.
	if !tc.ufcsImported(methodName, fn, loc) {
		return tc.unreachableReceiverHint(methodName, fn)
	}
	// It is a receiver function this file can see, so the receiver's *type* is what did
	// not fit — and the caller's message names only the type that failed, never the one
	// that would have worked. An overloaded name has said what it takes since it existed
	// (see above); a single-declaration one said nothing, which is the difference between
	// naming the symptom and naming the fix.
	if !isReceiver || param.Type == nil {
		return ""
	}
	want := tc.resolveTypeIfKnown(param.Type, fn.GetLocation())
	if want == nil {
		return ""
	}
	return fmt.Sprintf("; %s takes %s", methodName, want)
}

// unreachableReceiverHint is ufcsHint's answer for a receiver function another module
// declares that this call cannot reach (ufcsImported). Importing it is the edit only if that
// module exports it: a private one cannot be called from here however the file imports, so
// "import it" would send the reader to add an import that changes nothing (10/07).
func (tc *TypeChecker) unreachableReceiverHint(name string, fn *ast.LambdaExpr) string {
	module := tc.symTable.ModuleOfFile[fn.GetLocation().File]
	if !slices.Contains(tc.symTable.ExportingModules(name), module) {
		return fmt.Sprintf("; %s takes a `self` receiver but is private to module %q — only `pub` functions are callable from another module", name, module)
	}
	return fmt.Sprintf("; %s takes a `self` receiver in module %q — import it to call it method-style", name, module)
}

// fixedArrayHint names the edit for the one mismatch a reader cannot guess from the
// types alone: a fixed-array receiver against a combinator that takes a dynamic one.
//
// It fires for a fixed value — a `#[…]` literal or a binding holding one. The edits it
// names are the two that exist: build the array dynamic (`[…]`), or copy it (`.slice`).
//
// Keyed on *any* declaration of the name taking a dynamic array, so it covers the
// overloaded shape (`map`, declared for `[]t`, `Maybe<t>` and `Result<t, e>`) and the
// single one (`join`) with the same sentence.
func (tc *TypeChecker) fixedArrayHint(methodName string, recv types.Type, loc ast.Location) (string, bool) {
	sa, isStatic := recv.(types.StaticArrayType)
	if !isStatic {
		return "", false
	}
	for _, fn := range tc.symTable.FunctionsNamed(methodName) {
		param, isReceiver := ufcsReceiverParam(fn)
		if !isReceiver || param.Type == nil || !tc.ufcsImported(methodName, fn, loc) {
			continue
		}
		if _, wantsDyn := tc.resolveTypeIfKnown(param.Type, fn.GetLocation()).(types.DynamicArrayType); !wantsDyn {
			continue
		}
		return fmt.Sprintf(
			"; %s takes a dynamic array, and this is a fixed `[%d]T` — build it with `[…]` rather than `#[…]`, or copy it with `.slice(0, %d)` (widening it implicitly would allocate)",
			methodName, sa.Size, sa.Size), true
	}
	return "", false
}

// exprText renders a receiver expression for a diagnostic that suggests the call form.
// Only the shapes worth naming get their source spelling; anything else becomes a
// placeholder rather than a Go struct dump (GetName on a literal still renders as one —
// see todo.md's "Known bugs").
func exprText(e ast.Expression) string {
	switch x := e.(type) {
	case *ast.IdentifierExpr:
		return x.Name
	case *ast.MemberExpr:
		return fmt.Sprintf("%s.%s", exprText(x.Object), x.Property.Name)
	default:
		return "receiver"
	}
}

// desugarBuiltinFreeCall rewrites `sqrt(5.0)` into `5.0.sqrt()` in place — the first
// argument becomes the receiver and the rest stay arguments.
//
// desugarUFCSCall above is this function's mirror, and the pair is deliberate: one
// spelling is canonical for each kind of callee, and each desugar moves the other
// spelling onto it. A declared function is canonical as a *direct call*, so a method-form
// call on one is flattened into its arguments; a builtin is canonical as a *method*, since
// that is the only form its registry is keyed for, so a free-form call on one is folded
// back into a receiver.
//
// The caller has already established that there is at least one argument.
func desugarBuiltinFreeCall(call *ast.FunctionCallExpr, ident *ast.IdentifierExpr) {
	member := &ast.MemberExpr{Object: call.Arguments[0]}
	member.Property.Name = ident.Name
	member.Property.Location = ident.GetLocation()
	member.Location = ident.GetLocation()
	call.Function = member
	call.Arguments = call.Arguments[1:]
}
