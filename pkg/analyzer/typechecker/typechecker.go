package typechecker

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/Lyra-Language/lyra/pkg/ast"
	"github.com/Lyra-Language/lyra/pkg/ast/symbols"
	diag "github.com/Lyra-Language/lyra/pkg/diagnostic"
	"github.com/Lyra-Language/lyra/pkg/regex"
	"github.com/Lyra-Language/lyra/pkg/types"
	"github.com/Lyra-Language/lyra/pkg/typetable"
)

type TypeChecker struct {
	symTable    *symbols.SymbolTable
	scopeTable  *symbols.ScopeTable
	typeTable   *typetable.TypeTable
	methodTable *typetable.MethodTable
	scope       *symbols.Scope
	errors      []TypeError
	paramTypes  map[string]types.Type         // non-nil only while checking a function body
	paramMods   map[string]types.TypeModifier // ref/mut/own modifier per parameter, alongside paramTypes
	constParams map[string]bool               // names in paramTypes that are `const` generic parameters
	// implConstParams are the `const` parameters the trait impl being checked introduces.
	implConstParams []ast.GenericParam
	patternBound    map[string]bool           // names in paramTypes that came from a *pattern* (match arm, if-let), not a parameter
	paramHome       map[string]*symbols.Scope // per paramTypes name, the scope it was introduced in; a local binding between a use and it shadows the entry (name_resolution.go)
	// destructured holds the typed binding checkDestructuringDecl made for each name a
	// destructuring bound, for a use reaching its placeholder through a later binding's
	// Shadows chain (name_resolution.go).
	destructured map[destructuredName]*ast.VarDeclStmt
	// constructorValueReported holds the constructor lambdas already refused as untypable,
	// so the several paths that read a lambda's signature report one once.
	constructorValueReported map[*ast.LambdaExpr]bool
	// uninferredParams holds the lambda parameters reported as untypable — no annotation
	// and no context — so each is reported once, at the parameter, not at every use.
	uninferredParams map[*ast.Parameter]bool
	// sharedDefaults holds, per struct-field default too binding to copy (a lambda), the
	// instantiation it was first typed at, so a literal at another is refused once, by name,
	// rather than as a mismatch in the shared node (applyDefaultFields).
	sharedDefaults map[ast.Expression]sharedDefault
	// constBuiltinCalls holds the float-builtin method calls that a `const` initializer's
	// constancy walk accepted, pending the verification sweep at the end of the pass
	// (verifyConstBuiltinCalls, typechecker_const.go). The walk runs before the
	// initializer is inferred, so it can only match the method *name*; whether the name
	// reached the compiler's builtin or a declaration that shadows it is the method
	// table's answer, and the table has no entry until inference has run.
	constBuiltinCalls []*ast.FunctionCallExpr
	// embedConsts are the `embed("path")` calls that are a whole `const`'s initializer —
	// the one place embed.go allows one.
	embedConsts map[*ast.FunctionCallExpr]bool
	// walkingArm is set while checkNestedArmPattern walks a match arm, where a capitalized
	// name is a pattern the author meant to match rather than a binding they misspelled.
	walkingArm    bool
	resolvedTypes map[string]types.Type // cache for resolveType to avoid duplicate "unknown type" errors
	enclosingRet  *types.ReturnType     // declared return type of the lambda body currently being checked; nil at top level
	// enclosingFuncName names that same lambda, for the diagnostic checkReturnValue
	// builds. It rides alongside enclosingRet rather than being looked up, because by
	// the time a *nested* return is reached the only thing that still knows which
	// function this is, is the frame that set the return type.
	enclosingFuncName string
	// unsolvedContextVars are, for each call argument being inferred, the callee's type
	// variables its context (the parameter's type) still leaves open; see rigidTypeVarsAt.
	unsolvedContextVars []map[string]bool
	traitImpls          []*ast.TraitImplStmt // every impl block in the program, collected up front by Check; see resolveTraitMethod
	topLevelLambdas     []*ast.LambdaExpr    // every top-level function body, collected up front by Check; see enclosingTypeVars
	genericBounds       map[string][]string  // type-parameter name -> trait bounds in scope (from an impl's `where` clause) while checking its method bodies; see dispatchViaGenericBound
	publishing          map[string]bool      // impl-body candidate publications in progress, so a body reaching itself terminates; see publishImplBodyCandidates
	// declOfFunc/topLevelValues/inferring/checked back on-demand checking: the
	// declaration a top-level function's lambda belongs to, the top-level bindings that
	// are not functions, the ones currently being inferred (the cycle guard) and the ones
	// already checked (so nothing is checked twice). See typechecker_on_demand.go.
	declOfFunc     map[*ast.LambdaExpr]*ast.VarDeclStmt
	topLevelValues map[*ast.VarDeclStmt]bool
	inferringRet   map[*ast.VarDeclStmt]bool
	checkedDecls   map[*ast.VarDeclStmt]bool
	// inUnsafe is whether the expression being checked sits inside an `unsafe` block or an
	// `unsafe` function body. It exists so that "calling an unsafe function" can be
	// reported *here*, where the callee has been resolved — the syntactic pass that owns
	// the raw-pointer half could only match the callee's name, and a name does not
	// identify a declaration (hazard 9).
	inUnsafe bool
	// currentDefaultTrait names the trait whose default-method body is being checked, or
	// "" outside one. Read only by a diagnostic: inside a default, `Self` is a type
	// variable the compiler introduced rather than one the author wrote, so the generic
	// "add a `where Self: Trait` bound" advice names a clause no program can write.
	currentDefaultTrait string
	// currentImplMethod/currentImplType name the trait-impl method whose body is being
	// checked, or the zero values outside one. Read by showApplies, which must not
	// rewrite `${self}` inside `show` into a call to that same `show`.
	currentImplMethod ast.MethodName
	currentImplType   types.Type
	currentVarDecl    *ast.VarDeclStmt // the var decl whose initializer is currently being inferred; lets a self-reference in a rebind's initializer resolve to VarDeclStmt.Shadows (the prior binding) instead of itself
	// expectedType is the type the expression currently being inferred is required to
	// have — an annotation, a declared return type, a parameter type at a call site.
	// It exists for **return-type-driven generic inference** and is read at exactly one
	// place (inferGenericCall), because a type variable mentioned only in a callee's
	// return type cannot be solved from arguments and the context is the only thing that
	// knows it. A stack rather than a field: an initializer may contain another call.
	expectedTypes   []types.Type
	instantiations  *typetable.InstantiationTable   // generic call site -> the specialization it resolves to (instantiate.go); the backend monomorphizes from it
	inferring       map[ast.Expression]bool         // expression nodes whose inference is on the stack right now; the cycle guard in inferExprType
	lentArguments   map[ast.Expression]lentArgument // arguments passed to a `mut` or `ref` parameter (lend), for lyra-W032
	sweepingChecked bool                            // a sweep over checked statements is running: read recorded types, infer none (placeObjectType)
	resolvingTypes  map[string]bool                 // type names whose resolution is on the stack right now; the alias-cycle guard in resolveType
	// stampedDecls are the declarations whose nested type names have been given their
	// resolved identity (stampDeclaredNames). Once each: the walk rewrites the
	// declaration in place, and a second pass would be work with nothing to do.
	stampedDecls map[*ast.TypeDeclStmt]bool
	// stampedTraits are the traits whose method signatures have been stamped
	// (stampTraitSignatures).
	stampedTraits map[*ast.TraitDeclStmt]bool
	// aliasedTypeUses: AliasedTypeUses.
	aliasedTypeUses map[string]map[string]bool
	// constructorTypeUses: ConstructorTypeUses.
	constructorTypeUses map[string]map[string]bool
	// circularNewtypes are newtypes whose base chain leads back to themselves, found up
	// front by checkNewtypeCycles. Resolution refuses to hand one back, which is what
	// makes every newtype-stripping walk in the compiler terminate — see that function.
	circularNewtypes map[string]bool
	ufcsModules      map[string]map[string]bool               // file -> modules it reached through a UFCS call; see UFCSModules
	ufcsCallees      map[string]map[ast.Location]bool         // file -> spans of UFCS callees; see UFCSCallees
	ufcsRecvTypes    map[string]map[string]bool               // file -> type names its UFCS calls' receivers declare; see UFCSReceiverTypes
	defaultedCtors   map[ast.Expression]bool                  // data constructions whose instantiation came from defaulting an untyped payload; see markDefaultedConstruction
	badTurbofish     map[ast.Expression]bool                  // constructions whose turbofish had the wrong count — already reported, so lyra-E073 stays quiet
	partialSolves    map[ast.Expression]map[string]types.Type // what an incomplete construction (or join) did solve — `Ok(5)`'s t — for a branch join to merge; join_partial.go
	provisionalStamp bool                                     // set while a branch join pushes its instantiation onto the arms; see pushSettledInstantiation
	enclosingGen     *generatorContext                        // the `gen` body being checked, nil outside one; see checkYieldExpr
	// overflowReported guards checkLiteralRange: a leaf can be narrowed by more
	// than one context on the way down, and one too-large literal is one mistake.
	overflowReported map[ast.Expression]bool
	// boundReported guards checkGenericTypeBounds. One written type is resolved many
	// times over — every assignability question re-resolves it — so the report is keyed
	// by where it was written and what was written there, not by how often it is asked.
	boundReported map[genericBoundReport]bool
	// contextRefused is the same guard for an array element whose payload its element
	// context refused (elementTakesContext): a return body is inferred more than once with
	// its context pushed, and the refusal is one mistake.
	contextRefused map[ast.Expression]bool
	// constraintReported is that same guard for checkNewtypeConstraints, and it is
	// needed for the same reason one layer up: the check now rides propagateExpectedType,
	// which a generic call site reaches more than once for one argument (against the
	// declared signature and again against the instantiated one).
	constraintReported map[ast.Expression]bool
	// readoutReported is the same guard again, for checkImplicitNewtypeReadout.
	readoutReported map[ast.Expression]bool
	// constraintChecks holds the newtype-constraint checks the backend must emit at
	// run time — the sites the compile-time checks could not settle. Published rather
	// than re-derived, since only this pass knows what it managed to prove.
	constraintChecks *typetable.ConstraintTable
}

func New(symTable *symbols.SymbolTable, scopeTable *symbols.ScopeTable, typeTable *typetable.TypeTable) *TypeChecker {
	return &TypeChecker{
		symTable:         symTable,
		scopeTable:       scopeTable,
		typeTable:        typeTable,
		methodTable:      typetable.NewMethodTable(),
		instantiations:   typetable.NewInstantiationTable(),
		constraintChecks: typetable.NewConstraintTable(),
		// The entry module's scope, not the global one: top-level declarations live in
		// their module's scope now, and checkInModule swaps in the right one per
		// statement — this is only the starting point.
		scope:               symTable.EntryScope(),
		resolvedTypes:       make(map[string]types.Type),
		inferring:           make(map[ast.Expression]bool),
		resolvingTypes:      make(map[string]bool),
		circularNewtypes:    make(map[string]bool),
		stampedDecls:        make(map[*ast.TypeDeclStmt]bool),
		stampedTraits:       make(map[*ast.TraitDeclStmt]bool),
		aliasedTypeUses:     map[string]map[string]bool{},
		constructorTypeUses: map[string]map[string]bool{},
	}
}

// MethodTable exposes the call-site -> resolved-trait-method mapping built
// during Check, for passes that run after typechecking (e.g. the purity
// checker) and need to know which method body a given call dispatches to.
func (tc *TypeChecker) MethodTable() *typetable.MethodTable {
	return tc.methodTable
}

// UFCSModules reports, per file, which modules that file reached through a UFCS call
// (`p.scaled(2)` resolving to an imported `util.geom`'s `scaled`).
//
// It exists for the unused-import warning, which is otherwise *wrong* about exactly these
// imports. That check is syntactic — an import is used if its bound name appears as an
// identifier — and a UFCS call never writes the module's name. But the import is what
// permitted the call, so deleting it on the warning's advice breaks the build: the
// friendliest possible way to lose an hour. The typechecker is where the resolution
// happens, so it is where the fact has to come from.
func (tc *TypeChecker) UFCSModules() map[string]map[string]bool {
	return tc.ufcsModules
}

// UFCSCallees reports, per file, the **spans** of the callees a UFCS call synthesized —
// the position of `f` in `x.f(…)`.
//
// Its sibling above keeps an import alive; this one is how the name inside it can still be
// reported. A method call does not require the method's name in the import list (the
// decision of 09/22), so `import lib.{ f }` beside nothing but `x.f()` lists a name that
// does no work — but by the time the unused-import check walks the tree that callee is an
// ordinary `IdentifierExpr`, indistinguishable from a bare `f(x)`. The span is the only
// thing that tells them apart, so it is what gets recorded.
func (tc *TypeChecker) UFCSCallees() map[string]map[ast.Location]bool {
	return tc.ufcsCallees
}

// UFCSReceiverTypes reports, per file, the names of the types its cross-module method
// calls were declared on — `Reach` for `r.reaches(m, h)` finding `path`'s
// `reaches(self: Reach, …)`. A type listed in an import and only ever *called on* is used:
// its methods are what the file wants from it, and the listing is what reaches them.
func (tc *TypeChecker) UFCSReceiverTypes() map[string]map[string]bool {
	return tc.ufcsRecvTypes
}

// DispatchedTraits reports, per file, the **declared names** of the traits that file
// reached by a trait-method or operator dispatch — `(7).tag()` finding an imported
// module's `impl Tag for i64`, or `a + b` finding its `impl Add`.
//
// Same purpose as UFCSModules and the same failure without it: a dispatch never writes the
// trait's name, so the syntactic check advised deleting the import that brought the impl
// into the compile at all.
//
// **Keyed by name rather than by module, unlike the UFCS half**, and that is the whole
// difference between the two. A member list is per-name, so sparing the enclosing *import*
// would silence its other members too — trading one wrong warning for several missing ones,
// which is the worse direction: a warning nobody sees never gets acted on. A dispatch has a
// name to point at and the UFCS spelling does not, so each is keyed by the finest thing it
// knows.
//
// It is *derived* from what was published (`MethodTable.DispatchedImpls`) rather than
// recorded at each dispatch site, because there are ten of those and one table.
//
// Only a cross-module dispatch counts, on UFCSModules' rule: a file's own module and the
// prelude need no import, so neither can be the reason one exists.
func (tc *TypeChecker) DispatchedTraits() map[string]map[string]bool {
	byFile := map[string]map[string]bool{}
	for _, d := range tc.methodTable.DispatchedImpls() {
		module := tc.symTable.ModuleOfFile[d.Impl.GetLocation().File]
		if module == "" || module == tc.symTable.ModuleOfFile[d.At.File] || module == tc.symTable.PreludeModule {
			continue
		}
		if byFile[d.At.File] == nil {
			byFile[d.At.File] = map[string]bool{}
		}
		byFile[d.At.File][d.Impl.TraitName] = true
	}
	return byFile
}

// Instantiations returns the generic specializations the program uses — each call
// site's solved type-variable bindings. The backend monomorphizes from it.
func (tc *TypeChecker) Instantiations() *typetable.InstantiationTable {
	return tc.instantiations
}

// ConstraintChecks returns the newtype-constraint checks the backend must emit at
// run time — the construction sites this pass could not settle statically.
func (tc *TypeChecker) ConstraintChecks() *typetable.ConstraintTable {
	return tc.constraintChecks
}

// enterScope temporarily sets tc.scope to the scope recorded for node,
// then restores the previous scope. If node has no recorded scope (e.g. it
// was collected before ScopeTable was introduced) the call is a no-op.
func (tc *TypeChecker) enterScope(node ast.AstNode, fn func()) {
	scope, ok := tc.scopeTable.Get(node)
	if !ok {
		fn()
		return
	}
	old := tc.scope
	tc.scope = scope
	fn()
	tc.scope = old
}

func (tc *TypeChecker) Check(program *ast.Program) []TypeError {
	return tc.CheckFrom(program, 0)
}

// prepare runs the whole-program passes that must precede the per-statement loop. Split out
// so Check and CheckFrom cannot drift about what "before checking" means — they are the same
// function, differing only in where the loop starts.
func (tc *TypeChecker) prepare(program *ast.Program) {
	// Collected up front (not lazily) so a method call site can dispatch
	// against an impl declared later in the same file — Lyra has no
	// declare-before-use requirement for top-level type/trait/impl blocks.
	for _, stmt := range program.Statements {
		if impl, ok := stmt.(*ast.TraitImplStmt); ok {
			tc.traitImpls = append(tc.traitImpls, impl)
		}
		if decl, ok := stmt.(*ast.VarDeclStmt); ok {
			if lam, ok := decl.Value.(*ast.LambdaExpr); ok {
				tc.topLevelLambdas = append(tc.topLevelLambdas, lam)
			}
		}
		// **Every declaration's nested names are stamped before anything reads them.** It
		// happened lazily, when something resolved the declaration's own name — but a data
		// constructor is reached by *its* name, so `W(Inner { … })` and a `W(i)` pattern
		// read the declaration before `Wrap` was ever resolved, got an unstamped `Inner`,
		// and resolved it from the use site (declaringSite, 09/13).
		if decl, ok := stmt.(*ast.TypeDeclStmt); ok {
			tc.stampDeclaredNames(decl)
		}
		if trait, ok := stmt.(*ast.TraitDeclStmt); ok {
			tc.stampTraitSignatures(trait)
		}
	}
	// Before anything dispatches: two impls of one trait for one type make dispatch
	// depend on declaration order, which is not a property a program should have.
	// Indexed before anything is checked: a destructure may need a function declared
	// further down the file, and getting from the callee back to its declaration is what
	// lets that be checked on demand (typechecker_on_demand.go).
	tc.collectTopLevelFuncs(program)
	// Before *anything* resolves a type: a circular newtype has to be known before the
	// first walk that would follow its base chain, and that is not a walk this pass
	// controls the order of.
	tc.checkNewtypeCycles()
	// Before the bodies: a file naming a type it never imported is answered once, for
	// every position that names one, rather than by whichever resolver happens to reach it.
	tc.checkWrittenTypeNames()
	// Before any call resolves against a set: an overlap through an alias is the
	// declaration's error, and left in the set it is an ambiguity at every call.
	tc.checkOverloadAliasOverlap()
	tc.checkImplCoherence()
	// Trait default-method bodies, checked once each with Self abstract. After the impls
	// are collected: a call inside a default publishes one candidate per implementing
	// type, and a candidate set gathered before the impls were known would be empty.
	tc.checkTraitDefaultMethods(program)
	// Check top-level `const`s first, in declaration order, so a later statement —
	// a function body, or a subsequent const — that references one sees its resolved
	// type. Lyra has no declare-before-use requirement at the top level (the same
	// reason type/trait/impl blocks are collected up front above), and a const has
	// no storage, so its value must be typed before a use can read the width the
	// backend inlines. Each const is skipped in the main pass so it's checked once.
}

// isTopLevelConst reports whether a top-level statement is a `const` declaration.
func isTopLevelConst(node ast.AstNode) bool {
	vd, ok := node.(*ast.VarDeclStmt)
	return ok && vd.BindingKind == ast.BindingConst
}

func (tc *TypeChecker) checkNode(node ast.AstNode) {
	// Guard against both untyped nils and typed nils (e.g. (*ast.ExpressionStmt)(nil)
	// stored in an ast.AstNode interface — a common Go gotcha when sub-functions return
	// a concrete nil pointer that gets wrapped in the interface).
	if node == nil {
		return
	}
	if rv := reflect.ValueOf(node); rv.Kind() == reflect.Ptr && rv.IsNil() {
		return
	}
	switch n := node.(type) {
	case *ast.TypeDeclStmt:
		tc.checkTypeDecl(n)
	case *ast.VarDeclStmt:
		tc.checkVarDecl(n)
	case *ast.DestructuringDeclStmt:
		before := len(tc.errors)
		if t := tc.checkDestructuringDecl(n); t != nil && !tc.addedErrorSince(before) {
			tc.requireIrrefutable(n.Pattern, t,
				"`let %s = …` can fail to match, so it needs an `else` branch (`let … = … else { … }`)")
		}
	case *ast.IfDestructuringStmt:
		tc.checkIfDestructuringStmt(n)
	case *ast.ElseDestructuringStmt:
		tc.checkElseDestructuringStmt(n)
	case *ast.VarReassignmentStmt:
		tc.checkVarReassignment(n)
	case *ast.ExpressionStmt:
		tc.checkExpressionStmt(n)
	case *ast.ReturnStmt:
		tc.checkReturnStmt(n)
	case *ast.DerefAssignmentStmt:
		tc.checkDerefAssignment(n)
	case *ast.LValueAssignmentStmt:
		tc.checkLValueAssignment(n)
	case *ast.BooleanBinaryOpExpr:
		tc.checkBooleanBinaryOpExpr(n)
	case *ast.ExternDeclStmt:
		tc.checkExternDecl(n)
	case *ast.TraitImplStmt:
		tc.checkTraitImpl(n)
	case *ast.WithStmt:
		tc.checkWithStmt(n)
	}
}

// checkWithStmt refuses a `with`-arena statement: arenas are not implemented
// (lyra-E050). The grammar, the collector, a reserved runtime shim and the
// `PinnedRC` box sentinel all exist; nothing type-checks the arena expression and
// nothing lowers the statement.
//
// **This case's absence was the phantom.** With no arm here the arena expression
// was never inferred, so `with a = 42 { … }` was as acceptable as
// `with a = Arena.new(1024)` — and the latter escaped lyra-E035 (no associated
// functions) only because nothing looked at it. The body was checked, since it is
// reached as an ordinary block, which is what made the whole thing read as a
// working feature right up to `llvm: block statement lowering not implemented`.
//
// The **arena expression** is checked after the report — it is the half that was
// never checked at all, and checking it is what makes `with a = 42` and
// `with a = Arena.new(1024)` stop being equally acceptable. `Arena.new(…)`, the
// spelling every doc and the old discharge test used, turns out to be doubly
// unreachable: there is no `Arena` type declared anywhere, and Lyra has had no
// type-namespaced associated functions since 08/06 (lyra-E035). Nothing said so
// because nothing inferred it.
//
// **The body is checked too, and that is not just for its own diagnostics.**
// Allocation is a use-site property the typechecker *records* — the purity pass
// reads each construction's resolved flavor off the TypeTable — so a body nothing
// infers is a body whose `shared` constructions `noalloc` cannot see. That was the
// second layer of the same hole, underneath the arena discharge: removing the
// discharge alone still left `noalloc` blind inside a `with` block, because the
// types were never recorded. Checking the body is what actually closes it.
//
// Both run inside the scope the collector recorded for the statement, which is
// where the handle (`with a = …`) is registered, above the body block's own child
// scope. Checking from the enclosing scope instead reports every mention of the
// handle as undefined.
func (tc *TypeChecker) checkWithStmt(w *ast.WithStmt) {
	tc.addErrorCode(w.GetLocation(), SeverityError, diag.CodeArenaNotImplemented,
		"arena allocation is not implemented, so `with` cannot be used yet — "+
			"allocate normally (a `shared` value is reference-counted)")
	tc.enterScope(w, func() {
		if w.Arena != nil {
			tc.inferExprType(w.Arena)
		}
		if w.Body != nil {
			tc.inferExprType(w.Body)
		}
	})
}

func (tc *TypeChecker) checkTypeDecl(decl *ast.TypeDeclStmt) {
	if decl.IsAlias {
		// Resolve the alias's target here, at its declaration, rather than waiting for
		// a use. Resolution is what reports an unknown target and what detects a cycle
		// (`alias A = B` with `alias B = A`), and an alias nothing happens to mention
		// would otherwise be checked by nobody — a declaration that cannot mean
		// anything should not need a use site to be told so.
		tc.resolveType(decl.Type, decl.GetLocation())
		return
	}
	// A **union** does have a declaration-level rule, unlike the shapes below: every
	// member must be FFI-safe. Checked here rather than at a use because it is a
	// property of the declaration, and because a union nothing happens to mention would
	// otherwise go unchecked while still being the thing an ownership walk trusts.
	if ut, ok := decl.Type.(types.UnionType); ok {
		tc.checkUnionMembersAreFFISafe(decl, ut)
		return
	}
	// Only a constrained type has anything left to check at its declaration. A
	// struct, data or tuple declaration is checked by being *used*: its field types
	// resolve through resolveType at each reference, and there is no declaration-level
	// rule for it to violate. There was an empty checkStructDecl dispatched here until
	// 08/05, which read as "structs are checked" and did nothing.
	if ct, ok := decl.Type.(*types.ConstrainedType); ok {
		tc.checkConstrainedTypeDecl(decl, ct)
	}
}

// checkConstrainedTypeDecl validates the constraints on a constrained-type
// declaration. Currently this means compiling every PatternConstraint regex
// at type-declaration time so users see syntax errors immediately.
func (tc *TypeChecker) checkConstrainedTypeDecl(decl *ast.TypeDeclStmt, ct *types.ConstrainedType) {
	// Refused up front by checkNewtypeCycles; the rest of the checks all walk the base
	// chain, so there is nothing further to say about one that has none.
	if tc.circularNewtypes[ct.Name] {
		return
	}
	tc.checkNewtypeBaseIsStructural(decl, ct)
	for _, c := range ct.Constraints {
		pc, ok := c.(*types.PatternConstraint)
		if !ok {
			continue
		}
		body := pc.Body()
		if _, err := regex.Compile(body); err != nil {
			tc.addError(decl.GetLocation(), SeverityError,
				"type %s: invalid pattern constraint %s: %s",
				ct.Name, pc.Pattern, err)
		}
	}
}

func (tc *TypeChecker) checkExpressionStmt(n *ast.ExpressionStmt) {
	switch e := n.Expression.(type) {
	case *ast.MathAssignOpExpr:
		tc.checkMathAssignOp(e)
	case *ast.BooleanLiteralExpr:
		tc.checkBooleanLiteralExpr(e)
	case *ast.BooleanBinaryOpExpr:
		tc.checkBooleanBinaryOpExpr(e)
	case *ast.NotBooleanExpr:
		tc.checkNotBooleanExpr(e)
	case *ast.StringConcatExpr:
		tc.inferStringConcatExpr(e)
	case *ast.FunctionCallExpr:
		// inferExprType also handles type-conversion calls (e.g. f32(x)); for an
		// ordinary call it resolves to the callee's return type, which the
		// must-use check then inspects for a silently-dropped Result/Maybe.
		tc.checkMustUseResult(e, tc.inferExprType(e))
	case *ast.TryExpr:
		// `foo()?` propagates the error and yields the success payload; flag only
		// when that payload is itself an unhandled Result/Maybe (a nested one).
		tc.checkMustUseResult(e, tc.inferExprType(e))
	case *ast.IfExpr:
		tc.checkIfExpr(e, false)
	case *ast.MatchExpr:
		tc.checkMatchExpr(e, false)
	case *ast.ForInLoopExpr:
		tc.checkForInLoopExpr(e)
	case *ast.LoopExpr:
		tc.checkLoopExpr(e)
	case *ast.RangeExpr:
		tc.inferRangeExpr(e)
	default:
		// Any other expression in statement position is still inferred, so its own
		// errors surface. Without this, an expression kind not named above went
		// completely unchecked as a statement — a bare `a` naming nothing reported
		// no undefined-identifier error. It was masked in a *value* block, whose
		// trailing inferExprType checked the final statement as a side effect of
		// computing the block's type, and so showed up only once a block was checked
		// purely for effect (a loop body, an `if let` branch).
		tc.inferExprType(e)
	}
}

func (tc *TypeChecker) checkVarDecl(decl *ast.VarDeclStmt) {
	// A top-level value may have been checked already, out of order, because a function
	// above it read it first (forceCheckValue).
	if tc.topLevelValues[decl] && tc.markChecked(decl) {
		return
	}
	if decl.Value == nil {
		// Uninitialized declarations are not allowed: a binding must have a value
		// at its declaration so it can never be read before assignment. (Allowing
		// uninitialized `var` behind a definite-assignment pass may come later.)
		tc.addErrorCode(decl.GetLocation(), SeverityError, diag.CodeUninitializedDeclaration,
			"`%s %s` must be initialized: add `= <value>` (uninitialized declarations are not allowed)",
			decl.BindingKind, decl.Name)
		return
	}

	// A `const` must be evaluable at compile time: reject any initializer that
	// isn't a literal, another constant, or an expression built purely from those.
	if decl.BindingKind == ast.BindingConst {
		if call, ok := tc.embedCall(decl.Value); ok {
			if tc.embedConsts == nil {
				tc.embedConsts = map[*ast.FunctionCallExpr]bool{}
			}
			tc.embedConsts[call] = true
		} else {
			tc.checkConstInitializer(decl.Name, decl.Value)
		}
	}

	// Lambda values (function declarations) are handled separately.
	// Full lambda type inference is not yet implemented, so the regular
	// annotation check is skipped for them.
	if lambda, ok := decl.Value.(*ast.LambdaExpr); ok {
		// A top-level function may have been checked already, out of order, because a
		// destructure needed its return type before the main pass reached it. Checking the
		// body twice reports its diagnostics twice; see typechecker_on_demand.go.
		if _, isTopLevel := tc.declOfFunc[lambda]; isTopLevel && tc.markChecked(decl) {
			return
		}
		// An annotated binding is a context: `let g: (i64) -> i64 = (x) => x + 1` tells
		// the lambda what its parameter and return types are. This has to happen before
		// checkLambdaBody, which walks the body — after it, the body has already reported
		// `undefined symbol "x"` and left the return width unset.
		if decl.Type != nil {
			tc.elaborateLambdaInScope(decl.Value, decl.Type)
		}
		// Put this binding's `where` bounds in scope for its body, exactly as an impl's
		// are (checkTraitImpl). Without it a bound was collected and then read by
		// nobody: `let describe<t> where t: Show = (v: t) -> string => v.show()` reported
		// *"type parameter t has no method `show`; add a `where t: Trait` bound"* with
		// the bound sitting right there — the diagnostic naming the very fix the author
		// had already applied.
		restoreBounds := tc.pushGenericBounds(decl.GenericParams, decl.GetLocation())
		tc.checkLambdaBody(decl.Name, lambda)
		restoreBounds()
		// Record the binding's type. A local `let f = <lambda>` is a closure *value*
		// — the backend has to know it is one to frame it for release — and the
		// signature is what an indirect call through `f` is checked and lowered
		// against. Built from the declaration alone, since the body was just checked.
		sig := tc.lambdaSignature(lambda)
		recorded := types.Type(sig)
		if decl.Type != nil && sig != nil && len(decl.GenericParams) == 0 {
			resolved := tc.resolveType(decl.Type, decl.Location)
			// The annotation is **checked**, not assumed: elaborateLambda fills only
			// the blanks, so an explicitly mismatched signature — or a non-function
			// annotation on a lambda — used to be accepted silently and fail at
			// whatever called it. (Skipped for a generic binding, whose signature
			// still carries type variables assignability cannot judge.)
			if resolved != nil && !isAssignable(sig, resolved) {
				tc.addError(decl.GetLocation(), SeverityError,
					"%s: cannot assign %s to %s", decl.Name, sig, resolved)
			}
			// A **newtype over a function type wins the binding's type** (08/28): the
			// lambda is a construction written in place, aimed at the annotation —
			// exactly the array rule — so `let h: Handler = (n) => n + 1` makes `h`
			// nominal. Recording the lambda's own signature instead is what left such
			// a binding half-typed: the declaration checked clean and every later use
			// read a bare `(i64) -> i64` nothing treated as a Handler. Calls through
			// `h` still work, because a call looks through a function-type newtype
			// (callableSignature).
			if ct, isNewtype := resolved.(*types.ConstrainedType); isNewtype {
				if _, overFn := tc.stripNewtypeResolving(ct, decl.Location).(*types.LambdaType); overFn {
					recorded = resolved
				}
			}
		}
		tc.typeTable.Set(decl.Value, recorded)
		return
	}

	// Track the decl being initialized so a self-reference in its own
	// initializer (`let x = x + 1`, sequential rebinding) resolves to the prior
	// binding (decl.Shadows), not to this not-yet-typed declaration. Save/restore
	// handles a nested decl inside the initializer (`let a = { let b = ...; b }`).
	prevVarDecl := tc.currentVarDecl
	tc.currentVarDecl = decl
	// The annotation is a context for the *inference* of the value, not only a thing to
	// check it against afterwards. It has to be pushed here rather than left to
	// contextualType below, because a generic call reports its own failure inside
	// inferExprType — by the time the annotation is consulted the error is already filed.
	restoreExpected := tc.pushExpectedType(decl.Type, decl.Location)
	inferredType := tc.inferExprType(decl.Value)
	restoreExpected()
	tc.currentVarDecl = prevVarDecl
	if inferredType == nil {
		return
	}

	if decl.Type == nil {
		// promoteToDefault settles the tuple *type*'s element widths (and the outer
		// tuple the backend reads) to their i64/f64 defaults. The untyped element
		// *leaves* are intentionally left untyped — the same "unannotated leaf
		// stays untyped, backend maps it to the i64 default" rule scalars follow
		// (TestLiteralWidth_Unannotated_StaysUntyped); a narrowing annotation/
		// data-ctor/struct-field context is the only thing that fixes a leaf width.
		tc.typeTable.Set(decl.Value, promoteToDefault(inferredType))
		return
	}

	// Resolve user-defined type names (e.g. UnresolvedType{"Hex"} → *ConstrainedType)
	// so that assignability and constraint checks operate on the concrete type.
	resolvedDeclType := tc.resolveType(decl.Type, decl.Location)

	inferredType, reportedByContext := tc.contextualType(decl.Value, resolvedDeclType, inferredType)
	if reportedByContext {
		return // the propagation named the offending value
	}
	if !tc.checkStorable(decl.Value, inferredType, resolvedDeclType, decl.Type, decl.GetLocation(), decl.Name) {
		// The inferred type is recorded even on the failing path, so a later pass reading
		// this node sees what the value actually is rather than nothing.
		tc.typeTable.Set(decl.Value, inferredType)
		return
	}

	// Check that the literal value fits within the annotated integer type's range.
	// (The *newtype* constraint checks are not here: they ride propagateExpectedType
	// below, so they reach every position a newtype context flows to rather than only
	// a binding — see checkNewtypeConstraints.)
	tc.checkLiteralRange(decl.Name, decl.Value, resolvedDeclType)

	// The implicit-conversion rules are checked *here*, before the annotation is
	// recorded on the value below — after that the value node reads as the annotation
	// and the checks (which ride propagateExpectedType for every other position) would
	// see nothing being converted, in either direction. The later calls through
	// propagation are harmless for exactly that reason.
	if ct, isNewtype := resolvedDeclType.(*types.ConstrainedType); isNewtype {
		tc.checkImplicitNewtypeConversion(decl.Value, inferredType, ct)
	}
	tc.checkImplicitNewtypeReadout(decl.Value, inferredType, resolvedDeclType)

	// Store the annotation type — this is the effective type the expression is used as.
	// e.g. literal 42 annotated as i32 should be recorded as i32, not the untyped int.
	tc.typeTable.Set(decl.Value, resolvedDeclType)
	// Push the annotation down onto the value too — its width onto untyped literal
	// leaves, so the backend lowers `let x: u8 = 5 + 3` with u8 leaves, not i64
	// ones, and its `shared` flavor onto construction leaves (incl. inside
	// `match`/`if` arms), so `let n: shared Node = match … { … => Node{…} }`
	// heap-boxes the value the arm builds.
	tc.propagateExpectedType(decl.Value, resolvedDeclType)
}

// checkDestructuringDecl type-checks a destructuring declaration. It infers
// the RHS type, checks any whole-expression type annotation, then walks the
// pattern against that type (walkDestructuredPattern) — reporting any
// shape mismatch (tuple arity, missing struct field, pattern/type kind
// mismatch) — binding each name it introduces directly into the current
// (real) scope.
//
// Binding has to happen here, at typecheck time, rather than at collection
// time: unlike a plain `let x = ...`, a destructured name has no single
// initializer expression of its own to resolve a type from later (`x`'s type
// comes from caching `tc.typeTable.Get(x's Value)`; "a" and "b" in `let (a, b)
// = ...` share one Value, the whole tuple). The type of each name is only
// known once decl.Value has been inferred, so binding happens immediately
// after that, into the block scope already pushed by the collector — which is
// exactly why this is safe: it mutates the real `*symbols.Scope` for this
// block, so nested/sibling blocks stay correctly isolated, unlike a flat
// ad-hoc map would. `var`/`let mut` are threaded through so interior-mutation
// and purity checks treat a destructured name the same as any other binding.
// It answers the type the pattern was walked against, or nil when it was not walked.
func (tc *TypeChecker) checkDestructuringDecl(decl *ast.DestructuringDeclStmt) types.Type {
	if decl.Value == nil {
		return nil
	}
	inferredType := tc.inferExprType(decl.Value)
	if inferredType == nil {
		// The commonest cause is a callee declared *below* this line whose return type is
		// inferred: the main pass has not reached it, so there is nothing to decompose.
		// A destructure is the one position that cannot defer — each name's type comes
		// from decomposing the value here and now — so the callee is checked on demand
		// and the destructure retried. See typechecker_on_demand.go.
		if tc.forceCheckDestructureCallee(decl) {
			inferredType = tc.inferExprType(decl.Value)
		}
	}
	if inferredType == nil {
		// A type we could not infer binds nothing, and the names then report as undefined
		// at every use — a diagnostic that points at the line *after* this one while the
		// cause is elsewhere entirely. When the cause is a callee whose return type is
		// inferred rather than declared, say so and name the annotation.
		tc.reportDestructureOfInferredReturn(decl)
		return nil
	}
	// Upgrading a `weak` reference: `if let strong = w` binds a **`shared T`**, not
	// the `weak T` being tested. The whole point of the form is that the branch runs
	// only when the referent is still alive, and there it holds a real owning
	// reference — which is also why a weak reference has no other way to be read
	// (weak.go). The pattern must be a plain name: a destructuring pattern would
	// conflate "the referent is gone" with "it didn't match", two failures a reader
	// needs to tell apart.
	if wt, ok := types.StripNewtype(inferredType).(types.WeakType); ok {
		ident, isIdent := decl.Pattern.(*ast.IdentifierPattern)
		if !isIdent {
			tc.addError(decl.GetLocation(), SeverityError,
				"upgrading a `weak` reference binds a plain name (`if let s = w`), not a pattern")
			return nil
		}
		if ident.Name != "_" {
			tc.scope.Symbols[ident.Name] = &ast.VarDeclStmt{
				AstBase:      ast.AstBase{Location: decl.GetLocation()},
				Name:         ident.Name,
				NameLocation: ident.GetLocation(),
				Type:         types.WithAllocation(wt.Inner, types.Shared),
			}
		}
		return nil
	}

	// A tuple assignment's places are its context, since the `let` it desugars into has no
	// annotation to give one. See narrowToAssignedPlaces.
	if decl.Type == nil && len(decl.Assigns) > 0 {
		if narrowed := tc.narrowToAssignedPlaces(decl, inferredType); narrowed != nil {
			inferredType = narrowed
		}
	}

	// If there's a whole-expression type annotation, verify assignability.
	if decl.Type != nil {
		resolvedDeclType := tc.resolveType(decl.Type, decl.Location)
		if !tc.checkStorable(decl.Value, inferredType, resolvedDeclType, decl.Type, decl.GetLocation(), "") {
			return nil
		}
		inferredType = resolvedDeclType
		// The annotation's widths onto the value's untyped leaves, as checkVarDecl does: a
		// `let (n, x): (i32, f64) = (1, 2.0)` lowered its `1` as an i64 into an i32 binding,
		// which a closure capturing `n` then stored into an i32 slot — a backend panic.
		tc.typeTable.Set(decl.Value, resolvedDeclType)
		tc.propagateExpectedType(decl.Value, resolvedDeclType)
	}

	// **With no annotation the value settles to its defaults, exactly as an unannotated
	// scalar binding does** (checkVarDecl's no-annotation path) — `(10, 1)` is an
	// `(i64, i64)`, so the backend lowers the tuple at those widths.
	//
	// Recorded on the value but *not* substituted for inferredType, which the pattern walk
	// below reports shape mismatches against: `let (a, b) = 5` should say it cannot
	// destructure an *integer literal*, naming what was written, rather than the i64 that
	// literal would have settled to.
	if decl.Type == nil {
		tc.typeTable.Set(decl.Value, promoteToDefault(inferredType))
	}

	bindingKind := ast.BindingLet
	if decl.Keyword == "var" {
		bindingKind = ast.BindingVar
	}
	tc.walkDestructuredPattern(decl.Pattern, inferredType, func(name string, typ types.Type) {
		// Each bound name settles to its default too, for the reason the scalar form does.
		// Without it a destructured name kept an *untyped* type where `let j = 1` gives it
		// i64 — so `a + j` on a `u8` was neither adapted nor refused: the operator check
		// had no concrete type to object to, and the backend emitted `u8 + i64`, which
		// clang rejects outright ("Intrinsic called with incompatible signature"). The
		// scalar spelling reports `operator +: incompatible types: u8 and i64`, and both
		// spellings should give that answer.
		//
		// An annotation has already fixed the widths, and promoting a concrete type is
		// the identity, so this needs no condition.
		typ = promoteToDefault(typ)
		// Overwrite (rather than Define) so this typed entry replaces the
		// untyped DestructuringDeclStmt placeholder the collector registered for
		// this name; later identifier references then resolve to the leaf's
		// type. Genuine name conflicts are already reported by the collector's
		// collectPatternDeclaration, so no duplicate error is raised here.
		// NameLocation is the name's own span within the pattern: this entry is the
		// declaration every editor feature resolves the name to, and the statement's span
		// is what a rename would otherwise replace.
		var nameLoc ast.Location
		if b, ok := ast.PatternBindingNamed(decl.Pattern, name); ok {
			nameLoc = b.Loc
		}
		tc.recordBindingType(decl.Pattern, name, typ)
		typed := &ast.VarDeclStmt{
			AstBase:      ast.AstBase{Location: decl.GetLocation()},
			BindingKind:  bindingKind,
			IsMut:        decl.IsMut,
			Name:         name,
			NameLocation: nameLoc,
			Type:         typ,
			Shadows:      decl.Shadows[name],
		}
		tc.recordDestructured(decl, name, typed)
		// Not over a later binding of the name in this block (`let x = x + 1`), which
		// replaced the placeholder there and stays the entry — reaching this one through
		// its Shadows chain.
		if cur, ok := tc.scope.Symbols[name]; !ok || cur == ast.Named(decl) {
			tc.scope.Symbols[name] = typed
		}
	})
	return inferredType
}

// narrowToAssignedPlaces pushes a tuple assignment's place types into its right side, and
// answers the value's type afterwards (nil when nothing was pushed).
//
// `(a, b) = (4.0, 5.0)` desugars to `let (t0, t1) = (4.0, 5.0); a = t0; b = t1`, and
// without a context the temporaries settle to the literals' defaults — so an f32 place was
// handed an f64 and refused it, where `a = 4.0` narrows the literal. Each place is the
// context its stand-alone assignment would give, width and generic instantiation alike, so
// `(m, n) = (None, 1)` completes the `None` too.
//
// **An element is narrowed only where its own type is assignable to the place**, and
// otherwise keeps the type it inferred. The tuple arm of propagateExpectedType re-records
// the literal at the context's element types wholesale, so pushing a mismatched place
// would record `"s"` as the f32 it is not and the assignment below would pass it through.
// Left alone, that element reaches its place's assignment with its real type and is
// refused there, by the message the stand-alone spelling gives.
//
// The places are inferred quietly: each is inferred again, and reported, by its own
// assignment, and a place that cannot be typed simply gives no context.
func (tc *TypeChecker) narrowToAssignedPlaces(decl *ast.DestructuringDeclStmt, valueType types.Type) types.Type {
	tuple, ok := valueType.(types.TupleType)
	if !ok || len(tuple.Elements) != len(decl.Assigns) {
		return nil
	}
	errorCount := len(tc.errors)
	mark := tc.typeTable.Journal()
	expected := make([]types.Type, len(tuple.Elements))
	for i, stmt := range decl.Assigns {
		expected[i] = tuple.Elements[i]
		place := tc.assignedPlaceType(stmt)
		if place == nil || !isAssignable(tuple.Elements[i], place) {
			continue
		}
		expected[i] = place
	}
	// What was said is held back, and the types forgotten with it, so the place's own
	// assignment infers it again and says it (TypeTable.Journal).
	tc.typeTable.EndJournal(mark, tc.addedErrorSince(errorCount))
	tc.errors = tc.errors[:errorCount]
	context := types.TupleType{Name: tuple.Name, Elements: expected}
	tc.propagateExpectedType(decl.Value, context)
	tc.propagateInstantiation(decl.Value, context)
	if t, ok := tc.typeTable.Get(decl.Value); ok && t != nil {
		return t
	}
	return nil
}

// assignedPlaceType is the type of the place one of a tuple assignment's statements
// writes, or nil. It may report errors; narrowToAssignedPlaces discards them.
func (tc *TypeChecker) assignedPlaceType(stmt ast.Statement) types.Type {
	switch s := stmt.(type) {
	case *ast.VarReassignmentStmt:
		return tc.inferExprType(&ast.IdentifierExpr{
			ExprBase: ast.ExprBase{AstBase: ast.AstBase{Location: s.GetLocation()}},
			Name:     s.Name,
		})
	case *ast.LValueAssignmentStmt:
		return tc.inferExprType(s.Target)
	case *ast.DerefAssignmentStmt:
		if p, ok := types.StripNewtype(tc.inferExprType(s.Target.Operand)).(types.RawPointerType); ok {
			return tc.resolveTypeIfKnown(p.Pointee, s.GetLocation())
		}
	}
	return nil
}

// checkIfDestructuringStmt type-checks `if let pat = v { Then } else { Else }`.
// The collector pushed a scope around Then that holds pat's bound names (see
// CollectDestructuringIfStatement) and recorded it against stmt itself, so
// entering stmt's scope and binding there — via the same checkDestructuringDecl
// used for a plain `let` — makes the names resolvable from Then (a nested
// child scope of stmt's, so Lookup finds them through the parent chain) without
// leaking them into Else or the enclosing scope. Else is checked in whatever
// scope was already current (the enclosing one), matching reaching Else
// meaning the pattern failed to match.
func (tc *TypeChecker) checkIfDestructuringStmt(stmt *ast.IfDestructuringStmt) {
	tc.enterScope(stmt, func() {
		tc.checkDestructuringDecl(&stmt.DestructuringStatement)
	})
	// Both branches are checked *for effect*: an `if let` is a statement, so neither
	// branch is in value position and its last statement must not be treated as one
	// (which rejected an ordinary one-armed `if` at the end of a branch). Same
	// reasoning as a loop body — see checkBlockForEffect.
	tc.checkBlockForEffect(stmt.Then)
	if stmt.Else != nil {
		tc.checkBlockForEffect(stmt.Else)
	}
}

// checkElseDestructuringStmt type-checks `let pat = v else { Else }`. Unlike
// if-let, pat's names belong to the *enclosing* scope (persisting after the
// statement, like a plain `let`) — so binding goes through checkDestructuringDecl
// directly, no enterScope wrapper, writing into whatever scope is already
// current. Else is checked first so it never resolves the names being bound
// (matching the collector's CollectDestructuringElseStatement, which registers
// them only after collecting Else); the order has no effect on correctness
// here since Else type-checks in its own nested scope regardless, but mirrors
// the collector for readability.
func (tc *TypeChecker) checkElseDestructuringStmt(stmt *ast.ElseDestructuringStmt) {
	tc.checkBlockForEffect(stmt.Else) // a diverging branch, never a value
	tc.checkDestructuringDecl(&stmt.DestructuringStatement)
}

// walkDestructuredPattern recursively type-checks pat against t (the type it
// is being destructured against) and calls bind(name, type) for every
// identifier pat introduces, with the type its position/field corresponds to
// within t:
//   - tuple positions pair element-by-element; arity must match exactly
//     unless a RestPattern is present.
//   - struct fields pair by name against t's fields. A field's nested Pattern
//     — including the `{x: y}` rename form, which the collector represents
//     identically to a with-pattern field `{x: somePattern}` — is walked
//     recursively against that field's type; a rest field (`...rest`)
//     matches any remaining fields with no error (struct destructuring is
//     inherently partial).
//   - array elements all pair against the array's uniform element type
//     (no arity check: array length is often only known at runtime,
//     mirroring the existing leniency in checkArrayMatchArm); a *named* rest
//     element (`...rest`) binds the whole array type.
//   - a data pattern (`Some(x)`, `Ok(x)`, bare-payload `Some x`) resolves t to
//     a DataType, matches the named constructor, and pairs its nested Pattern
//     against that constructor's positional payload types
//     (bindDataPatternPayload) — same idea as a tuple, just sourced from the
//     constructor's declared params instead of a TupleType.
//
// Any mismatch (wrong tuple/constructor arity, missing struct field, unknown
// constructor, a pattern that doesn't match the *kind* of t) is reported as
// an error, and that sub-pattern's names are left unbound rather than
// guessed. An IdentifierPattern of "_" is the conventional discard and never
// binds.
func (tc *TypeChecker) walkDestructuredPattern(pat ast.Pattern, t types.Type, bind func(name string, typ types.Type)) {
	if pat == nil || t == nil {
		return
	}
	t = tc.resolveType(t, pat.GetLocation())

	switch p := pat.(type) {
	case *ast.IdentifierPattern:
		if p.Name != "_" {
			bind(p.Name, t)
		}

	case *ast.BindingPattern:
		// `name @ pattern` binds the name to the **whole** value and destructures it too,
		// which is the point of the form: `whole @ P { x }` gives you both `whole` and `x`.
		// Missing until 08/22, so the form parsed, collected, was entered into the arm's
		// scope by the collector — and bound nothing, leaving every use of either name as
		// *undefined identifier*. Found by unifying the bound-name walks: `EachPatternBinding`
		// said these names were bound and this, the pass that actually binds them,
		// disagreed.
		if p.Name != "_" {
			bind(p.Name, t)
		}
		tc.walkDestructuredPattern(p.Pattern, t, bind)

	case *ast.TuplePattern:
		// A generic named tuple (`Pair<i64>`) is its declaration's elements, substituted —
		// resolved here rather than above, so a binding of the whole value keeps the
		// instantiation's name. Missing until 09/13, and invisible while a match arm threw
		// this walk's errors away: `(Pair(a, b), n)` bound nothing.
		tt, ok := tc.resolveGenericAggregate(t, p.GetLocation()).(types.TupleType)
		if !ok {
			tc.addError(p.GetLocation(), SeverityError,
				"cannot destructure %s with a tuple pattern", t)
			return
		}
		positions, fits := ast.MatchPositions(p.Elements, len(tt.Elements))
		if !fits {
			tc.reportPositionalArity(p.GetLocation(), "tuple pattern", "tuple", p.Elements, len(tt.Elements))
			// Still bind every name: the ones that pair up with their element's type,
			// the rest with none. An unbound name reported "undefined identifier" at
			// each later use — a second diagnostic per use, pointing at the wrong line,
			// for the one mistake reported above. A name bound with no type is the
			// already-reported convention every nil type follows, so its uses stay
			// silent. This matters twice over for a tuple assignment, whose names are
			// synthesized and would have surfaced in those cascading messages.
			for i, el := range p.Elements {
				if _, isRest := el.(*ast.RestPattern); !isRest && i < len(tt.Elements) {
					tc.walkDestructuredPattern(el, tt.Elements[i], bind)
				} else {
					ast.EachPatternBinding(el, func(b ast.PatternBinding) { bind(b.Name, nil) })
				}
			}
			return
		}
		tc.bindPositions(positions, tt.Elements, bind)

	case *ast.ArrayPattern:
		elemType := arrayElementType(t)
		if elemType == nil {
			tc.addError(p.GetLocation(), SeverityError,
				"cannot destructure %s with an array pattern", t)
			return
		}
		for _, el := range p.Elements {
			if rp, isRest := el.(*ast.RestPattern); isRest {
				if rp.Identifier != "" {
					bind(rp.Identifier, t)
				}
				continue
			}
			tc.walkDestructuredPattern(el, elemType, bind)
		}

	case *ast.StructPattern:
		// A generic struct is its declaration's fields, substituted; see the tuple arm.
		fields := structFieldTypes(tc.resolveGenericAggregate(t, p.GetLocation()))
		if fields == nil {
			tc.addError(p.GetLocation(), SeverityError,
				"cannot destructure %s with a struct pattern", t)
			return
		}
		// A named struct pattern (`Pt { … }`) must name the destructured type.
		// Report a mismatch but still bind the fields below (best-effort), so the
		// body doesn't then cascade into spurious "undefined identifier" errors.
		if p.Name != "" {
			if nst, ok := t.(types.NamedStructType); ok && p.Name != nst.Name {
				tc.addError(p.GetLocation(), SeverityError,
					"struct pattern names %s but the value is %s", p.Name, nst.Name)
			}
		}
		for _, f := range p.Fields {
			if _, isRest := f.Pattern.(*ast.RestPattern); isRest {
				continue
			}
			fieldType, ok := fields[f.Name]
			if !ok {
				tc.addError(f.GetLocation(), SeverityError,
					"%s has no field %q", t, f.Name)
				continue
			}
			if f.Pattern != nil {
				tc.walkDestructuredPattern(f.Pattern, fieldType, bind)
			} else {
				// Resolved as the walk resolves `{ fill: f }`'s type on entry. A data
				// variant's record fields can still be unresolved names here, and until
				// 11/25 the shorthand `Box { fill }` in a match arm bound `fill` to the
				// unresolved nominal `Hue`, which then refused itself: "cannot assign Hue
				// to Hue".
				bind(f.Name, tc.resolveType(fieldType, f.GetLocation()))
			}
		}

	case *ast.DataPattern:
		// A *bare* capitalized name owning no constructor is almost never a
		// destructuring — it is a binding whose name is spelled the way the grammar
		// reserves for constants and constructors, so it parsed as a pattern to match.
		// Reported before the type is resolved at all, because the mistake does not
		// depend on the value: `let RAMP = Some(5)` would otherwise reach the arm below
		// and be told `RAMP` is not a constructor of `Maybe`, which is just as true and
		// just as unhelpful.
		if p.Pattern == nil {
			if _, isCtor := tc.findDataTypeByConstructor(p.Name, p.GetLocation()); !isCtor {
				if !tc.symTable.QualifiedFailed(p.GetLocation()) {
					tc.reportCapitalizedBindingName(p)
				}
				// Bind anyway, so the body does not then cascade into an "undefined
				// identifier" at every use — the same best-effort the struct arm above
				// takes, and for the same reason.
				bind(p.Name, t)
				return
			}
		}
		dt, ok := tc.resolveToDataType(t, p.GetLocation())
		if !ok {
			tc.addError(p.GetLocation(), SeverityError,
				"cannot destructure %s with a data pattern", t)
			return
		}
		var ctor *types.DataTypeConstructor
		for i := range dt.Constructors {
			if dt.Constructors[i].Name == p.Name {
				ctor = &dt.Constructors[i]
				break
			}
		}
		if ctor == nil {
			if !tc.symTable.QualifiedFailed(p.GetLocation()) {
				tc.addError(p.GetLocation(), SeverityError,
					"%s is not a constructor of %s", p.Name, dt.Name)
			}
			return
		}
		tc.bindDataPatternPayload(p, ctor, bind)

	case *ast.LiteralPattern, *ast.RangePattern, *ast.RegexPattern:
		// A test rather than a binding, so it binds nothing — but it is still checked
		// against the type in its position, by the same per-kind rule a `match` arm on a
		// scalar applies. Until 09/13 these fell through the switch unchecked, which a
		// match arm never noticed (its own checkArm runs first) and every other position
		// did: `let (x, 5) = (1, "s") else { … }` type-checked clean and the backend then
		// failed with *expected a quoted string pattern*.
		tc.foldPatternConstants(p)
		tc.checkScalarPattern(p, t)

	case *ast.OrPattern:
		// An alternation binds nothing (lyra-E090), so it is a test like the arm above — each
		// alternative checked against the same type, so `1 | "s"` is reported on the string
		// rather than on the alternation.
		for _, alt := range p.Alternatives {
			tc.walkDestructuredPattern(alt, t, bind)
		}

	case *ast.WildcardPattern:
		// Matches anything and binds nothing.

	case *ast.RestPattern:
		// A rest is an element of an array or struct pattern, and those arms consume it
		// before recursing; reaching one here means it sat somewhere else. The collector
		// refuses that position, so there is nothing further to report.

	case *ast.StructPatternField:
		// Only ever a member of StructPattern.Fields, which the struct arm walks itself.

	default:
		tc.addError(pat.GetLocation(), SeverityError,
			"internal: pattern kind %T is not handled by destructuring", pat)
	}
}

// checkScalarPattern checks a literal, range or regex pattern against the scalar type in
// its position, through the checker a `match` on that type uses — so one rule decides
// which of the three a bool, a number, a string or a rune admits, wherever the pattern is
// written. A non-scalar position admits none of them.
func (tc *TypeChecker) checkScalarPattern(p ast.Pattern, t types.Type) {
	kind := types.StripNewtype(t)
	switch {
	case types.IsBoolean(kind):
		tc.checkBoolMatchArm(p)
	case types.IsNumeric(kind):
		tc.checkNumericMatchArm(p, kind)
	case types.IsString(kind):
		tc.checkStringMatchArm(p)
	case isRuneType(kind):
		tc.checkRuneMatchArm(p)
	default:
		tc.addError(p.GetLocation(), SeverityError,
			"pattern %s cannot match a value of type %s", p.GetName(), t)
	}
}

// bindPositions walks each positional column against its type, and binds a named rest to
// the tuple of the positions it covers — `(a, ...r, z)` against `(i64, string, f64, bool)`
// binds `r: (string, f64)`. Always a tuple, whatever it covers: one position is a
// one-element tuple and none is `()`, so `r`'s type is decided by the pattern's shape
// rather than by how many elements happened to be left over.
func (tc *TypeChecker) bindPositions(positions ast.Positions, elemTypes []types.Type, bind func(name string, typ types.Type)) {
	for i, col := range positions.Columns {
		tc.walkDestructuredPattern(col, elemTypes[i], bind)
	}
	if r := positions.Rest; r != nil && r.Identifier != "" && r.Identifier != "_" {
		covered := make([]types.Type, positions.RestTo-positions.RestFrom)
		copy(covered, elemTypes[positions.RestFrom:positions.RestTo])
		bind(r.Identifier, types.TupleType{Elements: covered})
	}
}

// reportPositionalArity reports a positional pattern list that cannot line up against n
// positions (ast.MatchPositions): an exact count without a rest, a minimum with one.
func (tc *TypeChecker) reportPositionalArity(loc ast.Location, what, against string, elems []ast.Pattern, n int) {
	rests := 0
	for _, el := range elems {
		if _, ok := el.(*ast.RestPattern); ok {
			rests++
		}
	}
	if rests > 1 {
		return // lyra-E076, the collector's; no count would be the right one to name
	}
	if rests == 1 {
		tc.addError(loc, SeverityError, "%s needs at least %d element(s) but %s has %d",
			what, ast.MinPositions(elems), against, n)
		return
	}
	tc.addError(loc, SeverityError, "%s has %d element(s) but %s has %d", what, len(elems), against, n)
}

// requireIrrefutable reports lyra-E077 when pat can fail to match a value of type t, in a
// position with no failure path — a plain `let` or a parameter. The message is a format
// with one %s, the pattern.
//
// Until 09/13 only the backend refused these, so `lyrac check` and the editor passed a
// program `lyrac build` then rejected — and rejected with a Go struct dump for a struct
// pattern's name.
func (tc *TypeChecker) requireIrrefutable(pat ast.Pattern, t types.Type, format string) {
	if !tc.patternCoversType(pat, t, pat.GetLocation()) {
		tc.addErrorCode(pat.GetLocation(), SeverityError, diag.CodeRefutablePattern, format, pat.GetName())
	}
}

// patternCoversType reports whether pat matches every value of type t: a binding, wildcard or
// rest does; a literal, range, regex or array pattern (a length test) does not; a tuple or
// struct pattern does when each part does; and a `data` pattern does when its type has
// **one** constructor and the payload is covered. It is the typed counterpart of
// patternIsIrrefutable, which cannot see that last case — `let W(x) = w` on `data Wrap = W(i64)`
// can no more fail than `let (x) = t`.
//
// A shape the walk already refused answers true, so one mistake is not reported twice.
func (tc *TypeChecker) patternCoversType(pat ast.Pattern, t types.Type, loc ast.Location) bool {
	if t == nil {
		return true
	}
	t = tc.resolveType(t, loc)
	switch p := pat.(type) {
	case nil, *ast.WildcardPattern, *ast.IdentifierPattern, *ast.RestPattern:
		return true
	case *ast.BindingPattern:
		return tc.patternCoversType(p.Pattern, t, loc)
	case *ast.LiteralPattern, *ast.RangePattern, *ast.RegexPattern, *ast.ArrayPattern:
		return false
	case *ast.OrPattern:
		// One alternative that alone cannot fail. `Some(_) | None` also covers its type, but
		// a `let` that binds nothing has no use for the proof, so it stays `lyra-E077`.
		return slices.ContainsFunc(p.Alternatives, func(alt ast.Pattern) bool {
			return tc.patternCoversType(alt, t, loc)
		})
	case *ast.TuplePattern:
		tt, ok := tc.resolveGenericAggregate(t, loc).(types.TupleType)
		if !ok {
			return true
		}
		positions, fits := ast.MatchPositions(p.Elements, len(tt.Elements))
		if !fits {
			return true
		}
		for i, col := range positions.Columns {
			if !tc.patternCoversType(col, tt.Elements[i], loc) {
				return false
			}
		}
		return true
	case *ast.StructPattern:
		fields := structFieldTypes(tc.resolveGenericAggregate(t, loc))
		for _, f := range p.Fields {
			if ft, ok := fields[f.Name]; ok && !tc.patternCoversType(f.Pattern, ft, loc) {
				return false
			}
		}
		return true
	case *ast.DataPattern:
		dt, ok := tc.resolveToDataType(t, loc)
		if !ok || len(dt.Constructors) == 0 {
			return true
		}
		if len(dt.Constructors) != 1 {
			return false
		}
		flat := dt.Constructors[0].FieldTypes()
		cols, ok := payloadColumns(p.Pattern, len(flat))
		if !ok {
			return true
		}
		for i, col := range cols {
			if !tc.patternCoversType(col, flat[i], loc) {
				return false
			}
		}
		return true
	}
	return true
}

// isConstIdentifier mirrors the grammar's `const_identifier`, `/[A-Z][A-Z0-9_]*/`
// (tree-sitter-lyra/include/expressions/index.js). Written out rather than approximated as
// "is it all upper case", because it is the exact spelling `const` accepts and the whole
// point of the message below is to name a fix that compiles.
func isConstIdentifier(name string) bool {
	if name == "" || name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}

// reportCapitalizedBindingName reports lyra-E057 for a binding whose name parsed as a
// pattern instead — see that code's entry for why capitalization is syntax here.
//
// The two halves differ because the fixes do: `const` takes the SCREAMING_CASE spelling
// and only that, so it is the answer for `RAMP` and a syntax error for `Foo`.
func (tc *TypeChecker) reportCapitalizedBindingName(p *ast.DataPattern) {
	if tc.walkingArm {
		// In a match arm the name was meant as a value to compare against, and `const`
		// advice would tell the author to write the declaration they already have.
		tc.addErrorCode(p.GetLocation(), SeverityError, diag.CodeCapitalizedBindingName,
			"%q is not a constructor, and a match pattern cannot compare against a named value; bind a name and test it in a guard, as `v if v == %s`",
			p.Name, p.Name)
		return
	}
	if isConstIdentifier(p.Name) {
		tc.addErrorCode(p.GetLocation(), SeverityError, diag.CodeCapitalizedBindingName,
			"%q is spelled as a constant, so it is matched here rather than bound; write `const %s = ...` to declare a constant",
			p.Name, p.Name)
		return
	}
	tc.addErrorCode(p.GetLocation(), SeverityError, diag.CodeCapitalizedBindingName,
		"%q is spelled as a constructor, so it is matched here rather than bound; a binding's name must start with a lowercase letter",
		p.Name)
}

// bindDataPatternPayload pairs a DataPattern's nested Pattern (if any)
// against the matched constructor's positional payload types. `Ctor(...)`
// syntax always wraps the payload in a TuplePattern — even for a single
// argument (`Some(x)` is `Pattern: TuplePattern{[x]}`) — so a one-element
// TuplePattern against a one-param constructor is paired directly against
// that param's type, never treated as if the payload itself were a real
// tuple type. Bare `Ctor x` syntax (no parens) is only valid for a
// single-param constructor and binds directly. A zero-param constructor with
// no pattern (plain `None`) binds nothing; any arity mismatch is reported.
func (tc *TypeChecker) bindDataPatternPayload(p *ast.DataPattern, ctor *types.DataTypeConstructor, bind func(name string, typ types.Type)) {
	flat := ctor.FieldTypes()
	if p.Pattern == nil {
		if len(flat) != 0 {
			tc.addError(p.GetLocation(), SeverityError,
				"%s takes %d argument(s) but the pattern has none", p.Name, len(flat))
		}
		return
	}
	if tp, ok := p.Pattern.(*ast.TuplePattern); ok {
		// A void payload (`Ok` of a `Result<void, e>`) has no fields (FieldTypes), so
		// `Ok()` fits below as it stands. `Ok(_)` says the same thing — a wildcard over
		// nothing — and is **rewritten to `Ok()`**, so exhaustiveness, ownership and both
		// lowerings meet the one shape, as `Rect pair` becomes `Rect(...pair)` below.
		if len(flat) == 0 && len(ctor.Params) == 1 && len(tp.Elements) == 1 {
			if _, isWildcard := tp.Elements[0].(*ast.WildcardPattern); isWildcard {
				tp.Elements = nil
				return
			}
		}
		// Flat positional: `Rect(w, h)` against the flat field types `[i64, i64]`
		// (and `Circle(r)` against `[i64]`), with a `...rest` lining up as it does in a
		// tuple — `Tri(a, ...more)` binds `more: (i64, i64)`.
		if positions, fits := ast.MatchPositions(tp.Elements, len(flat)); fits {
			tc.bindPositions(positions, flat, bind)
			return
		}
		// A single tuple-typed param destructured as a whole: `MkPair((x, y))` for
		// `MkPair (a, b)`, where the sole param is the tuple and the pattern's one
		// element is a tuple sub-pattern matched against it.
		if len(tp.Elements) == 1 && len(ctor.Params) == 1 {
			tc.walkDestructuredPattern(tp.Elements[0], ctor.Params[0], bind)
			return
		}
		if ast.HasRest(tp.Elements) {
			tc.addError(p.GetLocation(), SeverityError,
				"%s takes %d argument(s) but the pattern needs at least %d", p.Name, len(flat), ast.MinPositions(tp.Elements))
			return
		}
		tc.addError(p.GetLocation(), SeverityError,
			"%s takes %d argument(s) but the pattern has %d", p.Name, len(flat), len(tp.Elements))
		return
	}
	// Bare single-payload with no parens: `Some x`.
	if len(flat) == 1 {
		tc.walkDestructuredPattern(p.Pattern, flat[0], bind)
		return
	}
	// A bare `_` stands for a whole multi-field payload — `Rect _` is `Rect(_, _)`, since
	// a wildcard binds and tests nothing (the backend's payloadFieldPatterns expands it).
	if _, isWildcard := p.Pattern.(*ast.WildcardPattern); isWildcard {
		return
	}
	// A single *name* for a multi-field payload (`Rect pair`) binds the payload as one tuple,
	// and is **rewritten to the rest pattern that already means that**: `Rect(...pair)`.
	// A rest covering every position binds a tuple of them, so the two spellings are one
	// pattern — and rewriting, rather than teaching the payload walks a second shape, is
	// what gives coverage, ownership and both lowerings the answer they already have for
	// the rest. Only here is the arity known; `Some x` (one field) stays a plain binding.
	if id, isName := p.Pattern.(*ast.IdentifierPattern); isName && len(flat) > 1 {
		loc := id.GetLocation()
		p.Pattern = &ast.TuplePattern{
			PatternBase: ast.PatternBase{AstBase: ast.AstBase{Location: loc}},
			Elements: []ast.Pattern{&ast.RestPattern{
				PatternBase: ast.PatternBase{AstBase: ast.AstBase{Location: loc}},
				Identifier:  id.Name,
			}},
		}
		tc.bindDataPatternPayload(p, ctor, bind)
		return
	}
	tc.addError(p.GetLocation(), SeverityError,
		"%s takes %d argument(s) but the pattern has 1", p.Name, len(flat))
}

// arrayElementType extracts the element type of a dynamic or static array
// type, or nil if t is neither.
func arrayElementType(t types.Type) types.Type {
	switch at := t.(type) {
	case types.DynamicArrayType:
		return at.ElementType
	case types.StaticArrayType:
		return at.ElementType
	}
	return nil
}

// structFields returns the fields of a named or anonymous struct type,
// with ok=false if t is neither.
func structFields(t types.Type) ([]types.StructField, bool) {
	switch st := t.(type) {
	case types.NamedStructType:
		return st.Fields, true
	case types.AnonymousStructType:
		return st.Fields, true
	}
	return nil, false
}

// resolveGenericAggregate turns a ParameterizedType into the declaration it names
// with this instantiation's type arguments substituted in — so `Box<i64>` becomes a
// struct whose `value` field is `i64`, `Pair<i64>` a tuple whose elements are `i64`,
// and `Maybe<string>` a data type whose payload is `string`. `Box<t>` (the Self type
// inside a generic impl body) keeps `value` as `t`, since `t` maps to itself there.
//
// This is what lets field access, tuple indexing, and method lookup work on a generic
// instance. Any other type — including a ParameterizedType whose head names nothing
// declared — is returned unchanged, so a caller can keep the original for trait
// dispatch, which needs the type arguments the substituted form no longer carries.
//
// All three aggregate shapes go through one function rather than a resolver each: they
// differ only in which member list gets substituted, and the alternative is three
// copies that can disagree about what an instantiation means.
func (tc *TypeChecker) resolveGenericAggregate(t types.Type, loc ast.Location) types.Type {
	p, ok := t.(types.ParameterizedType)
	if !ok {
		return t
	}
	decl, ok := tc.symTable.LookupTypeRef(p.Name, p.Key, loc)
	if !ok {
		return t
	}
	// The generic parameter names live on the declaration (the NamedStructType's own
	// GenericParams field is not populated by the collector today); pair them
	// positionally with the usage-site type arguments.
	subst := ast.BindGenericParams(decl.GenericParams, p.TypeArguments)
	switch d := decl.Type.(type) {
	case types.NamedStructType:
		fields := make([]types.StructField, len(d.Fields))
		copy(fields, d.Fields)
		for i := range fields {
			fields[i].Type = substituteGenerics(fields[i].Type, subst)
		}
		return types.WithAllocation(types.NamedStructType{
			Name:          d.Name,
			Fields:        fields,
			GenericParams: d.GenericParams,
			Allocation:    d.Allocation,
			Key:           d.Key,
		}, p.Allocation)
	case types.TupleType:
		elems := make([]types.Type, len(d.Elements))
		for i, el := range d.Elements {
			elems[i] = substituteGenerics(el, subst)
		}
		d.Elements = elems
		return types.WithAllocation(d, p.Allocation)
	case types.DataType:
		ctors := make([]types.DataTypeConstructor, len(d.Constructors))
		copy(ctors, d.Constructors)
		for i := range ctors {
			params := make([]types.Type, len(ctors[i].Params))
			for j, prm := range ctors[i].Params {
				params[j] = substituteGenerics(prm, subst)
			}
			ctors[i].Params = params
		}
		d.Constructors = ctors
		return types.WithAllocation(d, p.Allocation)
	case *types.ConstrainedType:
		// A generic `newtype` — `type Boxed<t> = t`, so `Boxed<i64>`'s base is i64.
		// The parameters had nowhere to be written until 08/07 (the grammar put them in
		// an ERROR node), so this arm had nothing to resolve and its absence cost
		// nothing; with them collected, a missing case here is the difference between
		// `Boxed<i64>` accepting an i64 and rejecting it.
		//
		// The constraints are carried across unsubstituted: a `range(0..<=100)` is a
		// bound on *values*, not a type, so it means the same thing at every
		// instantiation.
		return &types.ConstrainedType{
			Name:        d.Name,
			Type:        substituteGenerics(d.Type, subst),
			Constraints: d.Constraints,
		}
	}
	return t
}

// structFieldTypes maps each field name of a named or anonymous struct type
// to its type, or nil if t is neither.
func structFieldTypes(t types.Type) map[string]types.Type {
	fields, ok := structFields(t)
	if !ok {
		return nil
	}
	m := make(map[string]types.Type, len(fields))
	for _, f := range fields {
		m[f.Name] = f.Type
	}
	return m
}

// checkPatternConstraints tests a string-literal value against every
// PatternConstraint on the newtype.  Non-string values and non-pattern
// constraints are silently skipped — this is purely an extra check layered on
// top of the ordinary type-assignability check. Reached through
// checkNewtypeConstraints, which is what gets it applied in argument, return and
// element position rather than only at a binding.
func (tc *TypeChecker) checkPatternConstraints(value ast.Expression, ct *types.ConstrainedType) {
	strLit, ok := value.(*ast.StringLiteralExpr)
	if !ok {
		// **A value the compiler cannot read is matched at run time** as of 08/13,
		// against the DFA the backend compiles from this very pattern — so a
		// non-literal is ordinary code now, not a refusal. It was refused for one day,
		// when `range`/`values`/`step` gained traps and `pattern` had no way to join
		// them; building the matcher removed the reason.
		//
		// What is still refused is a pattern that **cannot be compiled to a table**
		// (lyra-E054): a lookbehind, whose gate depends on text preceding the input, or
		// a DFA too large to emit. Those are properties of the pattern rather than of
		// the value, so the report names the pattern — and refusing beats matching by
		// some other rule, since the compile-time and run-time answers for one
		// constraint must agree.
		if pc, isPattern := firstPatternConstraint(ct); isPattern {
			if _, err := regex.CompileMatcher(pc.Body(), regex.MaxTableStates); err != nil {
				if errors.Is(err, regex.ErrUncompilablePattern) {
					tc.addErrorCode(value.GetLocation(), SeverityError, diag.CodePatternValueNotProvable,
						"cannot build %s from a value the compiler cannot read: its pattern constraint %s "+
							"cannot be compiled to a runtime matcher (%v) — use a string literal",
						ct.Name, pc.Pattern, err)
				}
				// A pattern that does not *parse* is reported at the declaration; no
				// second report here.
			}
		}
		return
	}
	for _, c := range ct.Constraints {
		pc, ok := c.(*types.PatternConstraint)
		if !ok {
			continue
		}
		re, err := regex.Compile(pc.Body())
		if err != nil {
			// The broken regex is already reported at the type declaration site;
			// don't double-report here.
			continue
		}
		matched, err := re.MatchString(strLit.Value)
		if err != nil {
			continue // DFA capacity exceeded — don't block the user
		}
		if !matched {
			// pc.Pattern carries its own `r"…"` delimiters (pc.Body() strips them
			// for compilation), so the format string must not add a second pair — it did,
			// and the message read `pattern constraint r"r"^#[0-9a-f]{6}$""`.
			tc.addError(value.GetLocation(), SeverityError,
				"value %q does not satisfy pattern constraint %s of %s",
				strLit.Value, pc.Pattern, ct.Name)
		}
	}
}

// firstPatternConstraint returns the newtype's first `pattern(...)` constraint, if
// it declares one.
func firstPatternConstraint(ct *types.ConstrainedType) (*types.PatternConstraint, bool) {
	for _, c := range ct.Constraints {
		if pc, ok := c.(*types.PatternConstraint); ok {
			return pc, true
		}
	}
	return nil, false
}

// checkAssignToBinding verifies that value can be assigned to the existing
// binding named name. It enforces that the binding exists, is a reassignable
// variable, and that value's inferred type is assignable to the binding's
// effective type. Any failure emits the appropriate diagnostic and returns nil;
// on success it returns the binding's effective type so callers can run
// follow-up checks (e.g. an integer-literal range check). loc anchors the
// mutability and assignability errors.
func (tc *TypeChecker) checkAssignToBinding(name string, value ast.Expression, loc ast.Location) types.Type {
	target, found := tc.resolveAssignTarget(name, loc)
	if !found {
		return nil
	}
	// The value is checked even when the target rejected the write: a bad assignment
	// should not also swallow the errors inside its right-hand side, and the backend
	// reads the recorded types either way.
	res := tc.checkAssignedValue(name, value, target.typ, loc)
	if !target.writable {
		return nil
	}
	return res
}

// assignTarget is what a name on the left of an assignment resolves to: its type,
// and whether writing to it is allowed.
//
// A *rejected* target still carries its type. That is not an oddity — every caller
// goes on to check the right-hand side regardless, so that a refused assignment
// reports its own diagnostic without hiding the ones inside its value.
type assignTarget struct {
	typ      types.Type
	writable bool
}

// resolveAssignTarget enforces everything about the assignment *target* — that the
// name resolves, that it may be written, and what type it has — and deliberately
// says nothing about the value.
//
// The split exists because the two questions are genuinely independent for one
// operator: `x <<= n` must apply the target's mutability rules while typing `n` as a
// shift *count* (any integer) rather than as a value assignable to x, matching what
// `x = x << n` does. Folding the value check in here is what made the compound form
// stricter than the binary one.
func (tc *TypeChecker) resolveAssignTarget(name string, loc ast.Location) (assignTarget, bool) {
	// A parameter is not a VarDeclStmt in scope — it lives in paramTypes — and it
	// shadows any outer binding of the same name, so it is resolved first, unless a
	// local declared inside it is in effect here (paramAt, mirroring IdentifierExpr
	// resolution and checkLValueAssignment's ordering). Without this
	// the whole function bailed early on `n = …` for a parameter n, which meant the
	// assignment was **never type-checked at all**: no assignability check, no
	// literal-range check, and — because the RHS was never inferred — no diagnostic
	// even for an undefined identifier in it, plus no recorded types for the
	// backend. `n = "s"` on an `i64` parameter then panicked the backend on a
	// mismatched store, and `n = n + 1` failed it with "type not found".
	//
	// Reassigning a parameter is allowed only where the write *means* something:
	// `own` (the value was transferred to the callee, so the copy is its own) and
	// `mut` (a reference to the caller's storage, which is the point of the
	// modifier). A **borrowed** parameter — no modifier, or `ref` — is a view of a
	// value the caller still owns, so rebinding it can only touch the callee's copy
	// and the caller sees nothing; that is rejected (lyra-E025) rather than compiled
	// into a write that vanishes, the same call the captured-assignment check makes.
	//
	// It also restores consistency with the binding model: `let x = 5; x = 6` is an
	// error, and without this a bare parameter was effectively a `var` — the most
	// permissive rung — with no way to spell the immutable one. Shadowing is the
	// replacement (`let s = s ++ "!"`, at any type), which is why parameter shadowing
	// had to work first (name_resolution.go).
	if paramType, ok := tc.paramTypes[name]; ok && tc.paramAt(name, loc) {
		switch tc.paramMods[name] {
		case types.Own, types.Mut:
			return assignTarget{paramType, true}, true
		}
		if tc.constParams[name] {
			tc.addErrorCode(loc, SeverityError, diag.CodeBorrowedParamReassignment,
				"%s: cannot reassign a `const` parameter — it is a number fixed by each specialization", name)
			return assignTarget{paramType, false}, true
		}
		if tc.patternBound[name] {
			// Same rule, different thing: a match-arm / if-let binding borrows out of
			// the value being matched, which the scrutinee still owns. Saying
			// "parameter" here would name something the source does not contain.
			tc.addErrorCode(loc, SeverityError, diag.CodeBorrowedParamReassignment,
				"%s: cannot reassign a pattern binding — it borrows from the value being matched, so the write would only affect this local copy. Shadow it instead (`let %s = …`)",
				name, name)
		} else {
			tc.addErrorCode(loc, SeverityError, diag.CodeBorrowedParamReassignment,
				"%s: cannot reassign a borrowed parameter — the caller still owns the value, so the write would only affect this function's copy. Shadow it instead (`let %s = …`), or take it as `own %s` to rebind your own copy, or as `mut %s` to write through to the caller",
				name, name, name, name)
		}
		// Rejected, but the type still goes back so the caller can check the value.
		return assignTarget{paramType, false}, true
	}
	sym, ok := tc.lookupAt(name, loc)
	if !ok {
		return assignTarget{}, false
	}
	decl, ok := sym.(*ast.VarDeclStmt)
	if !ok {
		return assignTarget{}, false
	}
	if !decl.IsMutable() {
		tc.addImmutableBindingError(loc, name, decl.BindingKind)
		return assignTarget{}, false
	}
	effective := tc.effectiveType(decl)
	if effective == nil {
		return assignTarget{}, false
	}
	return assignTarget{effective, true}, true
}

// assignTargetType is the declared type of an assignment target, and **reports
// nothing** — the quiet half of resolveAssignTarget, for a caller that needs the type
// in order to decide *which* rules apply and would otherwise trigger that function's
// diagnostics a second time.
func (tc *TypeChecker) assignTargetType(name string, loc ast.Location) types.Type {
	if paramType, ok := tc.paramTypes[name]; ok && tc.paramAt(name, loc) {
		return paramType
	}
	sym, ok := tc.lookupAt(name, loc)
	if !ok {
		return nil
	}
	decl, ok := sym.(*ast.VarDeclStmt)
	if !ok {
		return nil
	}
	return tc.effectiveType(decl)
}

// checkStorable is the part every store into a slot genuinely shares: the value must be
// assignable to the target, and the two must agree about allocation. It reports the first
// failure and answers false; a caller that gets true still owes the checks its own position
// needs.
//
// **Only this prefix is shared, and that is the finding rather than a shortcoming.** Five
// sites store a value into a slot — a `let` with an annotation, a destructuring's whole
// value, a reassignment, an assignment through a member or index path, and a `return` — and
// beyond these two checks they diverge in almost every step: which of them push a literal's
// width down, which record the annotation on the value node, which run the implicit-newtype
// rules, and in what order. Some of those differences are open questions rather than
// oversights (checkLValueAssignment does no literal propagation, deliberately, and says so),
// and folding them into one function with a bag of options would turn a visible difference
// into a flag nobody reads.
//
// `shown` is what the message names the target as, which is not always `target`: the two
// annotated sites print the annotation *as written* so the diagnostic reads back as the
// source, while the others print the resolved type. `subject` prefixes the message with the
// binding's name where there is one, and is empty where there is not.
func (tc *TypeChecker) checkStorable(
	value ast.Expression, valueType, target types.Type, shown any, loc ast.Location, subject string,
) bool {
	if !tc.assignableValue(value, valueType, target) {
		var got any = valueType
		if g, w, qualified := mismatchNames(valueType, target); qualified {
			got, shown = g, w
		}
		if subject != "" {
			tc.addError(loc, SeverityError, "%s: cannot assign %s to %s", subject, got, shown)
		} else {
			tc.addError(loc, SeverityError, "cannot assign %s to %s", got, shown)
		}
		return false
	}
	if !tc.checkAllocationCompat(valueType, target, loc, subject) {
		return false
	}
	// **And the pair that check exempts.** It treats "one side Unspecified" as polymorphic,
	// which is true of a value written in place and false of one already materialised —
	// and by now `propagateExpectedType` has stamped the former with the target's flavor,
	// so re-reading the value's settled type tells the two apart. Every storing site funnels
	// through here, so this is one call rather than five (annotated init, a reassignment,
	// an interior write, a struct literal's field).
	tc.checkStoredFlavor(subject, value, valueType, target, loc)
	return true
}

// checkAssignedValue infers value and verifies it can be stored in a binding of
// type target, reporting an assignability or allocation-flavor mismatch. Returns
// target on success and nil on any failure. Shared by the variable and parameter
// paths of checkAssignToBinding so both apply exactly the same rules — inferring
// the RHS here is also what records its subexpression types for the backend.
func (tc *TypeChecker) checkAssignedValue(name string, value ast.Expression, target types.Type, loc ast.Location) types.Type {
	restoreExpected := tc.pushExpectedType(target, value.GetLocation())
	rhsType := tc.inferExprType(value)
	restoreExpected()
	if rhsType == nil {
		return nil
	}
	// The binding's type completes a construction before it is judged, as
	// checkLValueAssignment's target does: `r = Some([7, 8])` on a `Maybe<[]i64>` was
	// refused as a `Maybe<[2]i64>` that an annotated `let` of the same value accepted
	// (09/13). A payload the context already reported is not reported twice.
	rhsType, reported := tc.contextualType(value, target, rhsType)
	if reported || rhsType == nil {
		return nil
	}
	if !tc.checkStorable(value, rhsType, target, target, loc, name) {
		return nil
	}
	return target
}

func (tc *TypeChecker) checkVarReassignment(stmt *ast.VarReassignmentStmt) {
	effective := tc.checkAssignToBinding(stmt.Name, stmt.Value, stmt.GetLocation())
	if effective == nil {
		return
	}
	// Check that the literal value fits within the variable's integer type's range.
	// (Newtype constraints ride propagateExpectedType below — see checkNewtypeConstraints.)
	tc.checkLiteralRange(stmt.Name, stmt.Value, effective)
	// Record the variable's width on untyped literal leaves of the RHS (`x = x + 1`
	// where x: i8 lowers `1` as i8), matching an annotated let binding.
	tc.propagateExpectedType(stmt.Value, effective)
	// …**and the generic instantiation**, which the width recursion does not carry. A
	// construction that solves none of its parameters stays the bare declaration by
	// design, so `m = None` against a `Maybe<i64>` binding left `None` recorded as
	// `Maybe` and the backend had no layout to lower it at (`unknown named type
	// "Maybe"`, on a program that type-checks clean).
	//
	// Every site that pushes a context into a construction must pair these two calls.
	// This was the third to have only one — after the array arms (08/27) and the
	// comparison operands above — which is the argument for treating the pair as one
	// operation rather than two calls a new site has to remember.
	tc.propagateInstantiation(stmt.Value, effective)
}

// checkDerefAssignment handles the two statements that share this node. The
// grammar reuses it for **const reassignment**: `X = val` where X is a const
// identifier parses as a DerefAssignmentStmt wrapping the const IdentifierExpr,
// and that is the mistake to report. Anything else is a genuine pointer write
// (`p^ = v`) — see checkDerefWrite.
//
// The const case keeps precedence, so `X = val` reads as the assignment error it
// is rather than as a pointer operation the author never wrote. The pointer case
// has to be checked *here*: `WalkStmt` descends into the target's operand rather
// than the DerefExpr itself, so a pointer write is the one raw-pointer form that
// never reaches inferExprType's DerefExpr arm.
func (tc *TypeChecker) checkDerefAssignment(stmt *ast.DerefAssignmentStmt) {
	if ident, ok := stmt.Target.Operand.(*ast.IdentifierExpr); ok && ident.IsConst {
		tc.addImmutableBindingError(stmt.Target.Operand.GetLocation(), ident.Name, ast.BindingConst)
		return
	}
	tc.checkDerefWrite(stmt)
}

// checkLValueWritable enforces the mutability rule for an interior-mutation path
// (`p.x`, `arr[i]`, `grid[i].y`): the path must be rooted at a binding that permits
// interior mutation, i.e. a `var` or a `let mut`. A plain `let` is deeply immutable —
// interior mutation is rejected even several hops down the path (`a.b.c = v` walks back to
// `a`) — and no hop may traverse a `readonly` field.
//
// Split out of checkLValueAssignment so the **compound** form asks exactly the same
// questions: `xs[i].n += 1` and `xs[i].n = xs[i].n + 1` name the same place, so a rule that
// holds for one and not the other is a rule that depends on spelling.
func (tc *TypeChecker) checkLValueWritable(target ast.Expression) {
	// Enforce mutability of the root binding first; this is the point of the
	// statement form and should be reported even if the value doesn't type-check. The
	// rule is requireMutableRoot's, which `&mut` asks too; a namespaced global written
	// whole (`lib.count = 0`) is a reassignment, and needs a `var`.
	if m, decl, ok := tc.namespacedPlace(target); ok && m == target && !decl.IsMutable() {
		tc.addImmutableBindingError(m.GetLocation(), namespacedName(m), decl.BindingKind)
	} else {
		tc.requireMutableRoot(target, "assignment")
	}

	// A path through a pointer — `p^.x`, `p.offset(i)^.y` — writes the pointee, so the
	// question is the pointer's type, exactly as it is for `p^ = v` (lyra-E061). The deref
	// nearest the written place is the one that matters: the storage it names is where
	// the write lands, whatever the path to the pointer went through. rootIdentifier stops
	// at a deref, so without this such a path was checked against nothing at all.
	tc.checkPointerPathWritable(target)

	// A field declared `readonly` is frozen: it cannot be mutated even through a
	// mutable binding, and (like a deeply-immutable `let` binding) nothing
	// reached *through* it can be mutated either. Walk every member hop in the
	// path and reject the write if any traverses a frozen field.
	tc.checkFrozenFieldPath(target)
}

// checkPointerPathWritable reports lyra-E061 for an assignment path whose innermost
// storage is reached through a read-only pointer.
func (tc *TypeChecker) checkPointerPathWritable(target ast.Expression) {
	for {
		if object, ok := ast.PlaceObject(target); ok {
			target = object
			continue
		}
		switch e := target.(type) {
		case *ast.DerefExpr:
			if e.Operand == nil {
				return
			}
			operand := tc.inferExprType(e.Operand)
			if operand == nil {
				return
			}
			if ptr, ok := types.StripNewtype(operand).(types.RawPointerType); ok && !ptr.IsMut {
				tc.addErrorCode(e.GetLocation(), SeverityError, diag.CodeImmutablePointerWrite,
					"cannot write through %s: it is a read-only pointer — take it with `&mut` to "+
						"write through it", operand)
			}
			return
		default:
			return
		}
	}
}

// checkLValueAssignment type-checks an interior-mutation statement — `p.x = v`,
// `arr[i] = v`, `grid[i].y = v`.
func (tc *TypeChecker) checkLValueAssignment(stmt *ast.LValueAssignmentStmt) {
	tc.checkLValueWritable(stmt.Target)

	targetType := tc.inferExprType(stmt.Target)
	if targetType == nil {
		tc.inferExprType(stmt.Value)
		return
	}
	// The place's type is the value's context **while it is inferred**, as a binding's
	// annotation and a struct field's declared type are: a generic call whose variables no
	// argument reaches reports its own failure inside the inference, so a context applied
	// afterwards is too late — `self.cache = HashMap.new()` was "cannot infer type
	// variables k, v" though the field's type says both (10/27). A lambda is elaborated
	// from it first, as an argument is.
	tc.elaborateLambdaInScope(stmt.Value, targetType)
	restoreExpected := tc.pushExpectedType(targetType, stmt.Value.GetLocation())
	valueType := tc.inferExprType(stmt.Value)
	restoreExpected()
	if valueType == nil {
		return
	}
	// The target's type is the context that completes a partly solved construction, and
	// this is the fifth site to need it — `self.pending = None` names no type argument of
	// its own, so without this the `None` stays the bare `Maybe` *declaration* and the
	// backend fails to lower it at all (`unknown named type "Maybe"`). Same failure the
	// return position had before 08/05, one statement form over.
	//
	// It runs before the assignability check because a partly solved *struct* or named
	// tuple is not assignable to an instantiation of itself until the context has
	// completed it — see contextualType. `reported` suppresses the coarse "cannot assign"
	// when the propagation has already named the offending payload precisely.
	valueType, reportedByContext := tc.contextualType(stmt.Value, targetType, valueType)
	if reportedByContext || valueType == nil {
		return
	}
	// The value takes the target's type, exactly as the other two assignment paths make
	// it take a binding's. This path did no propagation at all until 08/22, and the note
	// here called that a separate question; writing `self.prev = []` in `std.tui` is what
	// answered it. An array literal is the case that *cannot* work without it, because a
	// literal's flavour is chosen by what it is used as: `["x"]` against a `[]string`
	// field inferred as a fixed `[1]string` and reached the backend as
	// `cannot store [1 x { i8*, i64, i64 }] into { i64, … }*`, and the empty `[]` had no
	// element type at all and arrived as `unknown type: %!s(<nil>)`. Both are hard
	// backend errors on programs the front end passed, which is rule 5 inverted — the
	// backend refusing to guess about something nobody had told it.
	//
	//
	// **After checkStorable, as a binding's assignment does** (checkAssignedValue). It ran
	// first until 10/19, and the check then read the value's type back from the table —
	// where propagation had just recorded the *target's* type on an array literal or a
	// comprehension whatever its elements were. So `h.items = [true]` (a `[]bool` into a
	// `[]Item` field) checked as `[]Item` into `[]Item`, passed, and reached the backend
	// as "cannot store i1 into %Item"; the same into a local was refused. The check
	// already admits what propagation then settles — a literal's flavour, an empty `[]` —
	// as it does for a binding's annotated `let`.
	if !tc.checkStorable(stmt.Value, valueType, targetType, targetType, stmt.GetLocation(), "") {
		return
	}
	tc.propagateExpectedType(stmt.Value, targetType)
	if t, ok := tc.typeTable.Get(stmt.Value); ok && t != nil {
		valueType = t
	}
	tc.checkLiteralRange(stmt.Target.GetName(), stmt.Value, targetType)
	if ct, ok := targetType.(*types.ConstrainedType); ok {
		tc.checkImplicitNewtypeConversion(stmt.Value, valueType, ct)
	}
	tc.checkImplicitNewtypeReadout(stmt.Value, valueType, targetType)
	tc.checkNewtypeConstraints(stmt.Value, targetType)
}

// reportDestructureOfInferredReturn reports lyra-E058 when a destructuring's value is a
// call whose return type is inferred and could not be worked out.
//
// Destructuring needs the element types at the point the pattern is walked, so it is the
// one position that cannot defer — binding the whole value is unaffected, and so is a
// scalar return. **Declaration order is no longer a cause**: a callee declared below its
// caller is checked on demand (typechecker_on_demand.go). What is left is the case that
// has no answer at all — two un-annotated functions destructuring each other's results,
// where computing either return type requires the other — and the case where the callee's
// own body failed to infer, which has already been reported at the body.
//
// Deliberately narrow: it fires only for a call to a function that genuinely has no return
// annotation. A nil type from any other cause has already been reported by whatever
// produced it, and a second, more confident message about the wrong thing is worse than
// the silence this replaces.
func (tc *TypeChecker) reportDestructureOfInferredReturn(decl *ast.DestructuringDeclStmt) {
	if _, isIdent := decl.Pattern.(*ast.IdentifierPattern); isIdent {
		return // a plain binding does not decompose, so this is not its problem
	}
	call, ok := decl.Value.(*ast.FunctionCallExpr)
	if !ok {
		return
	}
	callee, ok := call.Function.(*ast.IdentifierExpr)
	if !ok {
		return
	}
	fn, ok := tc.symTable.LookupFunctionFrom(callee.Name, decl.Value.GetLocation())
	if !ok || fn == nil || fn.ReturnType.Type != nil {
		return
	}
	tc.addErrorCode(decl.GetLocation(), SeverityError, diag.CodeDestructureOfInferredReturn,
		"cannot destructure the result of %q: its return type is inferred and could not be "+
			"worked out here — give it a return type annotation (`-> (i64, i64)` and so on). "+
			"Two functions that destructure each other's results need one on at least one "+
			"of them", callee.Name)
}

// rootIdentifier walks a member/index path back to the identifier it is rooted
// at (`grid[i].y` → `grid`). Returns nil when the path is not rooted at a plain
// identifier (e.g. a function-call result or a parenthesized expression), in
// which case interior-mutability cannot be attributed to a local binding.
func rootIdentifier(expr ast.Expression) *ast.IdentifierExpr {
	return ast.RootIdentifier(expr)
}

// checkFrozenFieldPath walks the member hops of an assignment target from the
// written field inward and reports a write that traverses a `readonly` field.
// The outermost hop (the field actually being written) is checked first so it is
// reported in preference to a frozen field deeper in the path. Index hops carry
// no field-mutability information and are skipped over.
func (tc *TypeChecker) checkFrozenFieldPath(target ast.Expression) {
	for {
		switch e := target.(type) {
		case *ast.MemberExpr:
			// `lib.queue`: another module's binding, the start of the path, not a field.
			if _, ok := tc.namespacedBinding(e); ok {
				return
			}
			objType := tc.resolveType(tc.inferExprType(e.Object), e.Object.GetLocation())
			if f, ok := structFieldByName(objType, e.Property.Name); ok && f.Frozen {
				tc.addError(e.GetLocation(), SeverityError,
					"cannot mutate readonly field %q: it is immutable after construction", e.Property.Name)
				return
			}
			target = e.Object
		default:
			object, ok := ast.PlaceObject(target)
			if !ok {
				return
			}
			target = object
		}
	}
}

// structFieldByName returns the named field of a (named or anonymous) struct type.
func structFieldByName(t types.Type, name string) (types.StructField, bool) {
	fields, _ := structFields(t)
	for _, f := range fields {
		if f.Name == name {
			return f, true
		}
	}
	return types.StructField{}, false
}

// addInteriorImmutableError reports an attempt to mutate the interior of a value
// reached through an immutable binding.
func (tc *TypeChecker) addInteriorImmutableError(loc ast.Location, name string, kind ast.BindingKind) {
	if kind == ast.BindingConst {
		tc.addImmutableBindingError(loc, name, kind)
		return
	}
	tc.addError(loc, SeverityError,
		"%s: `let` binding is deeply immutable; its interior cannot be mutated (use `let mut` to allow interior mutation, or `var` to also allow reassignment)", name)
}

// addPatternBindingImmutableError reports mutating the interior of a match-arm or `if let`
// binding. Such a name **borrows from the value being matched**, which is why reassigning
// it is already lyra-E025 — and until 09/13 its interior was the gap beside that rule:
// `W(h) => { h.s = "x" }` and `&mut s` were both accepted, a write into storage the
// scrutinee's owner still counts. The pointer form mattered most, since releasing the value
// a `p^ = v` overwrites is sound only because every `&mut` root owns what it holds.
func (tc *TypeChecker) addPatternBindingImmutableError(loc ast.Location, name string) {
	tc.addError(loc, SeverityError,
		"%s: a pattern binding borrows from the value being matched; its interior cannot be mutated (copy it into a binding of its own to mutate it: `let mut copy = %s`)", name, name)
}

// paramAllowsInteriorMutation reports whether a parameter with the given
// `ref`/`mut`/`own` modifier may have its interior mutated. A bare parameter
// (no modifier) and a `ref` parameter are immutable borrows; `mut` (mutable
// borrow) and `own` (owned local) both permit interior mutation.
func paramAllowsInteriorMutation(mod types.TypeModifier) bool {
	return mod == types.Mut || mod == types.Own
}

// addParamImmutableError reports an attempt to mutate the interior of a value
// reached through an immutable-borrow parameter (bare or `ref`).
func (tc *TypeChecker) addParamImmutableError(loc ast.Location, name string, mod types.TypeModifier) {
	kind := "an immutable borrow by default"
	if mod == types.Ref {
		kind = "a `ref` (immutable borrow)"
	}
	tc.addError(loc, SeverityError,
		"%s: parameter is %s; its interior cannot be mutated (declare it `mut <type>` to mutate the caller's value, or `own <type>` for an owned local copy)",
		name, kind)
}

func (tc *TypeChecker) checkMathAssignOp(expr *ast.MathAssignOpExpr) {
	// `xs[i].n += 1` — a member/index place rather than a binding. Everything below this
	// point is written in terms of a *name* (assignTargetType, resolveAssignTarget), which
	// a path does not have, so the interior form takes its own route and the binding form
	// is left exactly as it was.
	leftIdent, isIdent := expr.Left.(*ast.IdentifierExpr)
	if !isIdent {
		tc.checkMathAssignOpToLValue(expr)
		return
	}
	// **Record the target's own type on the target node.** `leftIdent` is the node
	// walk.go visits for this form, and nothing had ever given it a type — so a consumer
	// asking what `x` is in `x >>= n` had to ask about something else instead, and the
	// backend asked about the *count*. For every non-shift operator the count shares the
	// target's type (propagateExpectedType below sees to it), which is why that read the
	// right answer everywhere except a shift, where the count is deliberately typed
	// independently: `r >>= 1` on a `u8` took the untyped literal's signed default and
	// emitted `ashr`, so 200 >> 1 was 228 rather than 100.
	//
	// assignTargetType rather than resolveAssignTarget: this is a recording step, and the
	// reporting one runs below — asking twice prints an immutable-binding error twice.
	if target := tc.assignTargetType(leftIdent.Name, leftIdent.GetLocation()); target != nil {
		tc.typeTable.Set(leftIdent, target)
	}

	// `x <<= n` is `x = x << n`, and a shift's right operand is a *count* rather than
	// a value in the target's domain — so it is typed independently, exactly as the
	// binary form does (inferMathBinaryExpr). Routing it through checkAssignToBinding
	// would demand the count be assignable to x, which the binary spelling never asks
	// for: `x <<= count32` on a `u8` would need a conversion that `x = x << count32`
	// does not. That asymmetry is what this split exists to remove.
	if binOp, isBin := expr.Operator.BinaryOp(); isBin && binOp.IsShift() {
		target, found := tc.resolveAssignTarget(leftIdent.Name, expr.GetLocation())
		if !found {
			return
		}
		count := tc.inferExprType(expr.Right)
		if count == nil {
			return
		}
		if !isIntegerOperand(target.typ) || !isIntegerOperand(count) {
			tc.addError(expr.GetLocation(), SeverityError,
				"operator %s: operands must be integers, got %s and %s",
				expr.Operator, target.typ, count)
		}
		return
	}

	// `x += y` is `x = x + y`, so an overloaded `+` has to reach it — a working
	// `a + b` beside an `a += b` that crashes the backend is the first thing anyone
	// tries. Checked before checkAssignToBinding, whose assignability rule is the
	// wrong question here: an impl may take a *different* type on the right
	// (`(Self, i64) -> Self` scales a vector by a scalar), which assignability would
	// refuse, and it would equally *accept* two structs with no impl at all — which
	// is how `a += b` on two structs type-checked clean and then failed to lower
	// (rule 5 inverted, and pre-existing).
	if binOp, isBin := expr.Operator.BinaryOp(); isBin {
		// The target's type only — not resolveAssignTarget, which *reports* (immutable
		// binding, borrowed parameter). Asking it here and again through
		// checkAssignToBinding below would print each of those twice.
		if target := tc.assignTargetType(leftIdent.Name, leftIdent.GetLocation()); target != nil {
			if result, handled := tc.dispatchCompoundOperator(expr, binOp, target); handled {
				// The result is stored back into the target, so it must fit. Reported
				// here rather than left to the store, which is the backend's problem by
				// then; and it is a real possibility, since an impl's return type is
				// whatever the trait declared and need not be Self.
				if result != nil && !isAssignable(result, target) {
					tc.addError(expr.GetLocation(), SeverityError,
						"operator %s: the impl yields %s, which cannot be stored back into %s (%s)",
						expr.Operator, result, leftIdent.Name, target)
				}
				// Mutability is still the assignment's own rule, and dispatch says
				// nothing about it — so ask, and let it report.
				tc.resolveAssignTarget(leftIdent.Name, expr.GetLocation())
				return
			}
		}
	}

	effective := tc.checkAssignToBinding(leftIdent.Name, expr.Right, expr.GetLocation())
	if effective == nil {
		return
	}
	// No impl, so this is built-in arithmetic and the operands must be numeric.
	// `checkAssignToBinding` alone cannot say that: it asks whether the right side is
	// assignable to the left, which two structs of the same type satisfy — so
	// `a += b` on two `Vec2`s type-checked clean and failed to lower with "type not
	// found for *ast.StructInstanceExpr" (rule 5 inverted). The binary spelling
	// `a = a + b` always reported it; only the compound one did not.
	if _, isBin := expr.Operator.BinaryOp(); isBin && !types.IsNumeric(effective) {
		tc.addError(expr.GetLocation(), SeverityError,
			"operator %s: operands must be numeric, got %s — or implement `(_%s_)` for %s",
			expr.Operator, effective, strings.TrimSuffix(string(expr.Operator), "="), effective)
		return
	}
	// A bitwise compound assignment carries the binary operator's integers-only
	// rule onto the target too: `f &= 1` on a float is the same mistake as `f & 1`,
	// and it would otherwise slip through on the strength of the literal being
	// assignable to a float.
	if binOp, ok := expr.Operator.BinaryOp(); ok && binOp.IsBitwise() {
		if !isIntegerOperand(effective) {
			tc.addError(expr.GetLocation(), SeverityError,
				"operator %s: operands must be integers, got %s", expr.Operator, effective)
			return
		}
	}
	// Record the target's width on untyped literal leaves of the RHS, so
	// `i += 1` with a narrow `i` lowers `1` at that width (matching plain
	// reassignment — see checkVarReassignment) rather than the i64 default — and
	// each must fit it, as the place form (checkMathAssignOpToLValue) asks: without
	// it `d += 300` on a u8 passed, and `d += if c { 300 } else { 2 }` reached the
	// backend as an `if` merging i64 with i8 (10/19).
	tc.propagateExpectedType(expr.Right, effective)
	tc.checkLiteralRange("compound assignment", expr.Right, effective)
}

// checkMathAssignOpToLValue is checkMathAssignOp for a place that is not a binding:
// `counts[i].n += 1`, `p.x *= 2`.
//
// It asks the same three questions the binding form does, in the same order, against the
// path instead of a name: may this place be written, what is its type, and does the
// operator apply to it. The writability check is literally the one `=` uses
// (checkLValueWritable), which is the point — the compound form is the shorter spelling of
// `place = place op rhs`, so the two must agree about `readonly` fields and about which
// bindings permit interior mutation.
//
// A shift's count is typed independently here for the same reason it is in the binding
// form: `x <<= n` is `x = x << n`, and a count is not a value in the target's domain.
func (tc *TypeChecker) checkMathAssignOpToLValue(expr *ast.MathAssignOpExpr) {
	tc.checkLValueWritable(expr.Left)

	target := tc.inferExprType(expr.Left)
	if target == nil {
		return
	}
	binOp, isBin := expr.Operator.BinaryOp()
	if !isBin {
		return
	}
	if binOp.IsShift() {
		count := tc.inferExprType(expr.Right)
		if count == nil {
			return
		}
		if !isIntegerOperand(target) || !isIntegerOperand(count) {
			tc.addError(expr.GetLocation(), SeverityError,
				"operator %s: operands must be integers, got %s and %s",
				expr.Operator, target, count)
		}
		return
	}
	// An overloaded operator reaches the interior form too — `positions[i] += delta` on a
	// type with an `Add` impl is the call `positions[i] = positions[i] + delta` makes.
	if result, handled := tc.dispatchCompoundOperator(expr, binOp, target); handled {
		if result != nil && !isAssignable(result, target) {
			tc.addError(expr.GetLocation(), SeverityError,
				"operator %s: %s is not assignable back to %s", expr.Operator, result, target)
		}
		return
	}
	// The right operand is narrowed to the target's type and must fit it, which is the
	// same pair of calls the binding form makes through checkAssignToBinding.
	tc.propagateExpectedType(expr.Right, target)
	tc.checkLiteralRange("compound assignment", expr.Right, target)
	right := tc.inferExprType(expr.Right)
	if right == nil {
		return
	}
	if !tc.assignableValue(expr.Right, right, target) {
		tc.addError(expr.GetLocation(), SeverityError,
			"operator %s: cannot assign %s to %s", expr.Operator, right, target)
	}
}

func (tc *TypeChecker) checkBooleanLiteralExpr(expr *ast.BooleanLiteralExpr) {
	exprType := tc.inferExprType(expr)
	if exprType == nil {
		return
	}
	if !types.IsBoolean(exprType) {
		tc.addExpectedTypeError(expr, types.PrimitiveType{Name: types.Boolean}, exprType)
	}
}

func (tc *TypeChecker) checkNotBooleanExpr(expr *ast.NotBooleanExpr) {
	exprType := tc.inferExprType(expr.Expression)
	if exprType == nil {
		return
	}
	if !types.IsBoolean(exprType) {
		tc.addError(expr.GetLocation(), SeverityError,
			"'!' operator: operand must be boolean, got %s", exprType)
	}
}

func (tc *TypeChecker) checkBooleanBinaryOpExpr(expr *ast.BooleanBinaryOpExpr) {
	leftType, rightType := tc.inferComparisonOperands(expr)

	if leftType == nil || rightType == nil {
		return
	}

	switch expr.Operator {
	case ast.BooleanBinaryOpAnd, ast.BooleanBinaryOpOr:
		if !types.IsBoolean(leftType) || !types.IsBoolean(rightType) {
			tc.addError(expr.GetLocation(), SeverityError,
				"operator %s: operands must both be boolean, got %s and %s", expr.Operator, leftType, rightType)
		}
	case ast.BooleanBinaryOpEq, ast.BooleanBinaryOpNEq:
		// A type may *override* structural equality with an `Eq` impl. Checked before
		// the compatibility test, not after: the impl decides what equality means for
		// this type, so there is nothing for the structural rule to say about it.
		if tc.dispatchEq(expr, leftType, rightType) {
			return
		}
		// A union has no equality, and C does not give one either. Structural comparison
		// would have to pick a member, and the type is precisely the thing that does not
		// record which member is live; a byte-wise comparison would answer on padding
		// that no member names. Both are answers to a question the value cannot be
		// asked, so it is refused with the fix named — compare the member you know is
		// live, which is the same discipline the read itself demands.
		if unionOperand(leftType, rightType) != nil {
			ut := unionOperand(leftType, rightType)
			tc.addErrorCode(expr.GetLocation(), SeverityError, diag.CodeMalformedUnion,
				"operator %s: a union has no equality — nothing records which member of "+
					"%s is live, so there is no member to compare. Read the member you "+
					"know is live and compare that",
				expr.Operator, ut.Name)
			return
		}
		if !areEqualityCompatible(leftType, rightType) {
			tc.addIncompatibleTypesError(expr, string(expr.Operator), leftType, rightType)
		} else if tc.reportFunctionEquality(expr, leftType) || tc.reportFunctionEquality(expr, rightType) {
			return
		} else {
			// The float warning is *advice*, so it is emitted alongside the width
			// propagation rather than instead of it. It sat on an `else if` until
			// 08/13, which skipped propagation for exactly the comparisons it warned
			// about: `let x: f32 = 0.1` then `x == 0.1` left the literal at the f64
			// default, the backend emitted `fcmp oeq float %1, <double constant>`, and
			// **clang rejected the module** — a warning about precision that stopped
			// the program compiling at all. The relational operators never had it,
			// since their branch propagates unconditionally.
			// **Except a value compared with itself**: `x != x` raises no precision
			// question — it is exact, and true for NaN alone, which makes it the NaN
			// test (the prelude's float `min`/`max`/`clamp` use it). Only a bare name on
			// both sides qualifies; `f() != f()` compares two evaluations.
			_, leftFixed := types.AsFixed(leftType)
			_, rightFixed := types.AsFixed(rightType)
			if (isFloatType(leftType) || isFloatType(rightType)) && !leftFixed && !rightFixed && !isSelfComparison(expr) {
				tc.addWarning(expr.GetLocation(), diag.CodeImpreciseFloatEquality,
					"operator %s: comparing float values with == or != may give unexpected results due to floating-point precision", expr.Operator)
			}
			tc.propagateComparisonWidth(expr, leftType, rightType)
		}
	case ast.BooleanBinaryOpSpaceship:
		// `<=>` orders its operands, so it takes the *same* operand domain as `<`
		// and friends — with floats deliberately excluded, which is the one place it
		// is narrower than they are.
		//
		// **Floats are refused because NaN has no ordering.** `<` answers false for
		// every comparison involving NaN, which is a defensible lie for a two-way
		// answer; a three-way one has to say *which* of Less/Equal/Greater NaN is,
		// and every choice is wrong. C++ has a separate `partial_ordering` with an
		// `unordered` case for exactly this. Adding a fourth variant would make every
		// integer `match` carry a case that cannot occur, so the decision is deferred
		// rather than guessed — see todo.md.
		if isRuneType(leftType) && isRuneType(rightType) {
			return
		}
		// A fixed value has no NaN, and a float literal beside one is that fixed type.
		if _, fixed := types.AsFixed(leftType); fixed && isUntypedNumericOrFixed(rightType) {
			tc.propagateComparisonWidth(expr, leftType, rightType)
			return
		}
		if _, fixed := types.AsFixed(rightType); fixed && isUntypedNumericOrFixed(leftType) {
			tc.propagateComparisonWidth(expr, leftType, rightType)
			return
		}
		if isFloatType(leftType) || isFloatType(rightType) {
			tc.addError(expr.GetLocation(), SeverityError,
				"operator <=>: floats are not orderable three ways, because NaN is neither "+
					"less than, equal to, nor greater than anything; compare with < and == instead")
			return
		}
		// A user type orders through the prelude's `Ord` (ordering.lyra). Checked
		// before the numeric error, so the message stays right for a type that has no
		// ordering at all while a type that does simply works.
		if tc.dispatchOrdCompare(expr, leftType, rightType) {
			return
		}
		if !types.IsNumeric(leftType) || !types.IsNumeric(rightType) {
			tc.addError(expr.GetLocation(), SeverityError,
				"operator <=>: operands must be numeric or implement Ord%s, got %s and %s",
				tc.shadowedOrdHint(), leftType, rightType)
			return
		}
		if numericResultType(leftType, rightType) == nil {
			tc.addIncompatibleTypesError(expr, string(expr.Operator), leftType, rightType)
		} else {
			tc.propagateComparisonWidth(expr, leftType, rightType)
		}
	case ast.BooleanBinaryOpLT, ast.BooleanBinaryOpLTE, ast.BooleanBinaryOpGT, ast.BooleanBinaryOpGTE:
		// Two runes are ordered by code point, which is what makes classification
		// expressible (`c >= 'a' && c <= 'z'`). `rune` stays *non-numeric* — it has
		// no arithmetic — so this is a comparison rule, not a numeric one, and a
		// rune only ever orders against another rune: mixing it with an integer
		// needs an explicit `i32(c)`, keeping the code-point/number boundary
		// written down.
		if isRuneType(leftType) && isRuneType(rightType) {
			return
		}
		// `<` `<=` `>` `>=` on a user type derive from the same `Ord::compare` `<=>`
		// uses, so an impl cannot make them disagree — one method, one ordering.
		if tc.dispatchOrdCompare(expr, leftType, rightType) {
			return
		}
		if !types.IsNumeric(leftType) || !types.IsNumeric(rightType) {
			tc.addError(expr.GetLocation(), SeverityError,
				"operator %s: operands must be numeric or implement Ord%s, got %s and %s",
				expr.Operator, tc.shadowedOrdHint(), leftType, rightType)
			return
		}
		if numericResultType(leftType, rightType) == nil {
			tc.addIncompatibleTypesError(expr, string(expr.Operator), leftType, rightType)
		} else {
			tc.propagateComparisonWidth(expr, leftType, rightType)
		}
	}
}

// inferComparisonOperands infers a binary operator's two operands — for `==` and `!=`,
// a **construction against a typed value takes that value's type as its context**, the
// other operand inferred first: `m == Some(0.4)` on a `Maybe<f32>` builds a
// `Maybe<f32>`, as `let n: Maybe<f32> = Some(0.4)` does. Inferred alone, the construction
// settled its literal to the default — `Maybe<f64>` — and the comparison was refused as
// incompatible (09/30, Vega). A literal operand needs none of this
// (propagateComparisonWidth narrows it after), and two constructions have no typed side
// to learn from.
func (tc *TypeChecker) inferComparisonOperands(expr *ast.BooleanBinaryOpExpr) (types.Type, types.Type) {
	if expr.Operator == ast.BooleanBinaryOpEq || expr.Operator == ast.BooleanBinaryOpNEq {
		leftBuilds, rightBuilds := isConstruction(expr.Left), isConstruction(expr.Right)
		if rightBuilds && !leftBuilds {
			left := tc.inferExprType(expr.Left)
			return left, tc.inferAgainst(expr.Right, left)
		}
		if leftBuilds && !rightBuilds {
			right := tc.inferExprType(expr.Right)
			return tc.inferAgainst(expr.Left, right), right
		}
	}
	return tc.inferExprType(expr.Left), tc.inferExprType(expr.Right)
}

// isConstruction reports whether e builds a data value in place: a bare constructor
// (`None`) or one applied to a payload (`Some(0.4)`, a named tuple literal in the AST).
func isConstruction(e ast.Expression) bool {
	switch v := e.(type) {
	case *ast.DataConstructorExpr:
		return true
	case *ast.TupleLiteralExpr:
		return v.Name != ""
	}
	return false
}

// inferAgainst infers a construction and completes it at `context`'s instantiation, as
// an annotated binding completes its value (checkAssignedValue → contextualType) — nothing
// when the context is itself unknown or still a literal's guess. A payload that cannot fill
// the context is left as it was, and the comparison reports the two types.
func (tc *TypeChecker) inferAgainst(e ast.Expression, context types.Type) types.Type {
	t := tc.inferExprType(e)
	if t == nil || context == nil || !mentionsNoTypeVar(context) || hasUntypedLeaf(context) {
		return t
	}
	if completed, reported := tc.contextualType(e, context, t); !reported && completed != nil {
		return completed
	}
	return t
}

// propagateComparisonWidth pushes the common concrete width of a comparison down
// onto whichever operand held untyped literals. Unlike arithmetic, a comparison's
// own result is bool, so the shared width comes from the operands themselves
// (`numericResultType`) rather than the expression's type — e.g. `i8(x) < 3`
// gives common type i8, so `3` is recorded as i8 and the backend emits a single
// i8 `icmp` instead of mixing i8 and i64.
func (tc *TypeChecker) propagateComparisonWidth(expr *ast.BooleanBinaryOpExpr, leftType, rightType types.Type) {
	// `p == nullptr` is the whole reason the literal exists, and the comparison is the
	// one context that supplies a pointee without an annotation anywhere in sight. The
	// typed side is the context for the untyped one, which is what the numeric ladder
	// below does for `x == 5` — the difference is only that a pointer has no common
	// type to compute, since the two sides are already the same type or an error.
	// `p == nullptr` is the whole reason the literal exists, and the comparison is the
	// one context that supplies a pointee with no annotation in sight.
	//
	// **Only the unpinned side is given a context.** Pushing the pointer type onto both
	// would hand a real operand a context it does not need — and where that operand is a
	// `type Window = ^u8`, the stripped `^u8` reads as an implicit read-out and draws
	// lyra-E047 about a comparison whose two sides are one type. Two already-typed
	// pointers need nothing from this at all.
	if pt := nullPtrComparisonPointee(leftType, rightType); pt != nil {
		if isUntypedNullPtr(leftType) {
			tc.propagateExpectedType(expr.Left, pt)
		}
		if isUntypedNullPtr(rightType) {
			tc.propagateExpectedType(expr.Right, pt)
		}
		return
	}
	// **A bare nullary constructor takes the other side's instantiation.** `m == None`
	// leaves `None` recorded as the bare `Maybe` — a constructor solving none of its
	// parameters is always the declaration, by design — and the backend then has no
	// layout to lower it at, failing with `unknown named type "Maybe"` on a program that
	// type-checks clean.
	//
	// This is the *same* omission the array arms had before 08/27: every site that pushes
	// a context into a construction must pair `propagateExpectedType` with
	// `propagateInstantiation`, and the comparison was pushing width alone. `[None; 8]`
	// against `[]Maybe<i64>` failed identically, for identically the same reason.
	//
	// Both operands are offered it: `propagateInstantiation` is a no-op on anything that
	// is not a construction, so the side that already has a type is untouched, and
	// `None == m` works as well as `m == None`.
	if inst := comparisonInstantiation(leftType, rightType); inst != nil {
		tc.propagateInstantiation(expr.Left, inst)
		tc.propagateInstantiation(expr.Right, inst)
		return
	}
	// **An aggregate of literals takes the typed side's type**, as a lone literal takes a
	// typed number's width below. `bytes == [1, 2]` with `bytes: []u8` left the literal's
	// elements at their i64 default, and the backend called the `[]u8` equality function
	// on an `[]i64` — invalid IR clang-15's typed pointers refuse and Apple's clang lets
	// through (09/29, found by `std.sevenzip` comparing method ids). Only the side still
	// holding untyped leaves is given a context, as with `nullptr`.
	if hasUntypedLeaf(rightType) && !hasUntypedLeaf(leftType) && isAggregateType(rightType) {
		tc.propagateExpectedType(expr.Right, leftType)
		return
	}
	if hasUntypedLeaf(leftType) && !hasUntypedLeaf(rightType) && isAggregateType(leftType) {
		tc.propagateExpectedType(expr.Left, rightType)
		return
	}
	common := numericResultType(leftType, rightType)
	if common == nil {
		return
	}
	tc.floatifyUntypedIntOperands(common, expr.Left, expr.Right)
	tc.propagateExpectedType(expr.Left, common)
	tc.propagateExpectedType(expr.Right, common)
}

// hasUntypedLeaf reports whether a type still holds a literal's provisional type
// anywhere an array or tuple reaches: `[]integer literal`, `(u8, float literal)`.
func hasUntypedLeaf(t types.Type) bool {
	switch v := t.(type) {
	case types.DynamicArrayType:
		return hasUntypedLeaf(v.ElementType)
	case types.StaticArrayType:
		return hasUntypedLeaf(v.ElementType)
	case types.TupleType:
		for _, element := range v.Elements {
			if hasUntypedLeaf(element) {
				return true
			}
		}
		return false
	}
	return isUntypedLiteralType(t)
}

// isAggregateType reports whether a type is an array or a tuple.
func isAggregateType(t types.Type) bool {
	switch t.(type) {
	case types.DynamicArrayType, types.StaticArrayType, types.TupleType:
		return true
	}
	return false
}

// floatifyUntypedIntOperands makes an untyped integer operand an untyped *float* when the
// operation it sits in is one: `5 < 5.0`, `5 == 5.0`, `5 * 2.5`.
//
// **An integer literal takes a float's width wherever a float is what it meets** — the rule
// `x < 1` and `let y: f64 = 1` already follow for a typed float. With a float *literal* on
// the other side there was nothing concrete to push, so the integer leaf kept its i64
// default: `<` passed the checker and crashed the backend, `let z = 5 * 2.5` became an
// `i64` multiply over a `double`, and `==` refused the pair outright (09/13). Re-recorded as
// an untyped float, the leaf is still open to a context — `let f: f32 = 5 * 2.5` narrows it to
// f32 — and settles to f64 otherwise, which is how the backend lowers an untyped float.
func (tc *TypeChecker) floatifyUntypedIntOperands(result types.Type, operands ...ast.Expression) {
	if p, ok := result.(types.PrimitiveType); !ok || p.Name != types.UntypedFloat {
		return
	}
	for _, operand := range operands {
		tc.floatifyUntypedInts(operand)
	}
}

// floatifyUntypedInts re-records the untyped-integer literal leaves of e, and the
// arithmetic over them, as untyped floats.
func (tc *TypeChecker) floatifyUntypedInts(e ast.Expression) {
	t, ok := tc.typeTable.Get(e)
	if !ok || !isUntypedIntType(t) {
		return
	}
	switch v := e.(type) {
	case *ast.IntegerLiteralExpr:
		if v.IsWide() {
			return // a magnitude past 64 bits has no exact float; leave it to be reported
		}
	case *ast.NegationExpr:
		tc.floatifyUntypedInts(v.Operand)
	case *ast.MathBinaryOpExpr:
		if v.Operator.IsShift() {
			return // integers only; the operator check reports a float operand
		}
		tc.floatifyUntypedInts(v.Left)
		tc.floatifyUntypedInts(v.Right)
	default:
		return
	}
	tc.typeTable.Set(e, types.PrimitiveType{Name: types.UntypedFloat})
}

// comparisonInstantiation is the instantiated generic type among two compared operands,
// or nil when neither is one.
//
// Either side will do, and there is no ambiguity to resolve: the two are already known
// equality-compatible, so if both are instantiated they are the same instantiation, and if
// only one is then the other is the bare declaration that needs it.
func comparisonInstantiation(a, b types.Type) types.Type {
	if pt, ok := types.StripNewtype(a).(types.ParameterizedType); ok {
		return pt
	}
	if pt, ok := types.StripNewtype(b).(types.ParameterizedType); ok {
		return pt
	}
	return nil
}

// nullPtrComparisonPointee is the pointer type an unpinned `nullptr` takes from the
// other side of a `==`/`!=`, or nil when neither side is one.
//
// **Newtypes are stripped**, which is what makes a handle type work: a
// `type Window = ^u8` is a pointer at run time, and `w == nullptr` is the whole reason
// a binding declares one. The literal is pinned to the *base* pointer, since that is what
// it will be lowered as — the newtype's identity belongs to the operand that has it.
//
// **The mutable side never wins.** `^mut T` and `^T` compare, since mutability is a
// permission to write and not part of an address's identity, and pinning a `nullptr` to
// the mutable one would hand it a permission the comparison did not ask for. So a
// mismatched pair answers the *immutable* type, which both sides are assignable to.
//
// Two unpinned literals answer nil rather than inventing a pointee: `nullptr ==
// nullptr` has no type to compare at, and lyra-E069 says so at each of them.
func nullPtrComparisonPointee(a, b types.Type) types.Type {
	// **Newtypes are stripped first**, which is what makes a handle type work: a
	// `type Window = ^u8` is a pointer at run time and `w == nullptr` is the whole
	// reason a binding declares one. Without this the comparison did not pin the
	// literal and reported lyra-E069 about a `nullptr` that had a pointer right beside
	// it. Found writing the SDL3 bindings, where every opaque handle is such a newtype.
	ap, aIsPtr := types.StripNewtype(a).(types.RawPointerType)
	bp, bIsPtr := types.StripNewtype(b).(types.RawPointerType)
	switch {
	case aIsPtr && bIsPtr:
		if ap.IsMut != bp.IsMut {
			return types.RawPointerType{Pointee: ap.Pointee, IsMut: false}
		}
		return ap
	case aIsPtr && isUntypedNullPtr(b):
		return ap
	case bIsPtr && isUntypedNullPtr(a):
		return bp
	}
	return nil
}

func (tc *TypeChecker) addImmutableBindingError(loc ast.Location, name string, kind ast.BindingKind) {
	switch kind {
	case ast.BindingConst:
		tc.addError(loc, SeverityError,
			"%s: 'const' binding is immutable and cannot be reassigned", name)
	default: // BindingLet
		tc.addError(loc, SeverityError,
			"%s: 'let' binding is immutable; use 'var' to allow reassignment", name)
	}
}

func (tc *TypeChecker) addExpectedTypeError(expr ast.Expression, expected, actual types.Type) {
	tc.addError(expr.GetLocation(), SeverityError,
		"%s: expected %s, got %s instead", expr.GetName(), expected, actual)
}

func (tc *TypeChecker) addIncompatibleTypesError(expr ast.Expression, operator string, leftType, rightType types.Type) {
	tc.addError(expr.GetLocation(), SeverityError,
		"operator %s: incompatible types: %s and %s", operator, leftType, rightType)
}

// effectiveType returns the concrete type of a declaration: the annotation if
// present (resolved through the symbol table), or the TypeTable entry recorded
// when the initializer was checked.
func (tc *TypeChecker) effectiveType(decl *ast.VarDeclStmt) types.Type {
	if decl.Type != nil {
		return tc.resolveType(decl.Type, decl.Location)
	}
	if decl.Value != nil {
		if t, ok := tc.typeTable.Get(decl.Value); ok {
			return t
		}
		// Not checked yet — a module's `var shown = false` below the function assigning it:
		// a literal's type is its own wherever it is asked (the read's arm in
		// inferExprTypeUncached says why this matters).
		if isPlainLiteral(decl.Value) {
			return tc.inferExprType(decl.Value)
		}
	}
	return nil
}

// resolveTypeWith walks a type's composites, applying `leaf` at every
// UnresolvedType it reaches, and returns the type with those names resolved.
//
// **This walk exists once on purpose.** resolveType and resolveTypeIfKnown below
// are the same recursion over the same composites and differ only in what they do
// at an unknown *name* — report it, or hand it back untouched — so for a long time
// they were two copies of ~120 lines that had to be edited in tandem. They were not:
// resolveType grew `*LambdaType` and `ParameterizedType` cases (assignability
// rejecting a type against *itself*, "cannot assign `Box<Pt>` to `Box<Pt>`") and its
// twin did not, which produced the identical self-rejection in *return* position on
// 08/03 — "expected `Maybe<weak Node>`, got `Maybe<weak Node>`". lyra/CLAUDE.md hazard 8
// prescribes the fix taken here: one walk parameterized by the leaf, so a composite added later cannot reach one
// resolver and miss the other.
//
// Each composite case is here for a failure of its own, all the same shape — an
// unresolved name *inside* a type made two spellings of one type compare unequal:
// a named element (`[3]Node`, `(Node, Node)`) against a literal's resolved element;
// a `weak Node` referent; a type *argument* (`Box<Pt>`), which is the case every such
// switch forgets because the name is never at the leaf; and a function type's
// parameters and return (`(g: (Pair) -> i64)`), which bit exactly where a signature
// is long enough to want a named type.
//
// `*types.LambdaType` is copied rather than rewritten in place: it is the one type
// here held by pointer, so the value being resolved is shared with the declaration
// every other reference reads, and mutating it would resolve one site's names into
// everyone's type. The value composites are safe to assign through because the type
// switch already binds a copy.
func (tc *TypeChecker) resolveTypeWith(t types.Type, loc ast.Location, leaf func(types.UnresolvedType, ast.Location) types.Type) types.Type {
	return walkTypeNames(t, loc, leaf, tc.expandParameterizedNewtype, tc.stampParameterizedKey)
}

// stampParameterizedKey answers the identity key a written `Name<…>` reference means from
// loc — `""` where the name resolves to nothing there. stampNames' rule for the
// parameterized form: the name belongs to the module that wrote it, and the key is what
// the backend resolves it by from any lowering context (a monomorphized prelude function
// is lowered in the prelude's module, where a shared name — two modules' `pub Placed` —
// resolves to nothing). See keyedReceiver, which stamps the same key on a method's
// receiver for the same reason.
func (tc *TypeChecker) stampParameterizedKey(name string, loc ast.Location) string {
	if tc.symTable == nil {
		return ""
	}
	if _, ok := tc.symTable.LookupTypeFrom(name, loc); ok {
		return tc.symTable.TypeKey(name, loc)
	}
	return ""
}

// walkTypeNames is resolveTypeWith's walk without a TypeChecker, so a caller holding only
// a symbol table (expandAliases, for UFCSCallable) shares the one recursion rather than
// growing a second. expandNewtype is resolveTypeWith's parameterized-newtype hook; nil
// leaves a ParameterizedType as its arguments resolved. keyStamp stamps a written
// `Name<…>`'s head with the declaration it names from loc ("") where the name resolves to
// nothing; nil leaves the key as it stands.
func walkTypeNames(t types.Type, loc ast.Location, leaf func(types.UnresolvedType, ast.Location) types.Type,
	expandNewtype func(types.ParameterizedType, ast.Location) (types.Type, bool),
	keyStamp func(string, ast.Location) string) types.Type {
	recur := func(inner types.Type) types.Type { return walkTypeNames(inner, loc, leaf, expandNewtype, keyStamp) }
	switch tt := t.(type) {
	case types.UnresolvedType:
		return leaf(tt, loc)
	case types.StaticArrayType:
		if tt.ElementType != nil {
			tt.ElementType = recur(tt.ElementType)
		}
		return tt
	case types.DynamicArrayType:
		if tt.ElementType != nil {
			tt.ElementType = recur(tt.ElementType)
		}
		return tt
	case types.TupleType:
		if len(tt.Elements) > 0 {
			elems := make([]types.Type, len(tt.Elements))
			for i, e := range tt.Elements {
				elems[i] = recur(e)
			}
			tt.Elements = elems
		}
		return tt
	case types.WeakType:
		if tt.Inner != nil {
			tt.Inner = recur(tt.Inner)
		}
		return tt
	case types.RawPointerType:
		// Added 08/22, for exactly the failure this comment block describes: a pointee
		// left unresolved made `^mut CULong` and `^mut u64` different types, so
		// `&mut room` could not be passed to a C in/out parameter — which is what a
		// pointer parameter at the boundary *is*. The pointee is invariant, so an
		// unresolved name there is not a near-miss, it is a rejection.
		if tt.Pointee != nil {
			tt.Pointee = recur(tt.Pointee)
		}
		return tt
	case types.ParameterizedType:
		if tt.Key == "" && keyStamp != nil {
			if k := keyStamp(tt.Name, loc); k != "" {
				tt.Key = k
			}
		}
		if len(tt.TypeArguments) > 0 {
			args := make([]types.Type, len(tt.TypeArguments))
			for i, a := range tt.TypeArguments {
				args[i] = recur(a)
			}
			tt.TypeArguments = args
		}
		// A parameterized **newtype** expands here, unlike a parameterized struct or
		// data type which stays a ParameterizedType for the instantiation machinery.
		// The asymmetry is the point: a newtype *is* its base plus a nominal name, so
		// `Boxed<i64>` has to become a ConstrainedType over `i64` for the rest of the
		// compiler to treat it the way it already treats `type Plain = i64`. Left
		// unexpanded, `StripNewtype` finds no ConstrainedType and every assignment to it
		// is rejected — `cannot assign integer literal to Boxed<i64>`.
		if expandNewtype != nil {
			if expanded, ok := expandNewtype(tt, loc); ok {
				return expanded
			}
		}
		return tt
	case *types.LambdaType:
		resolved := *tt
		if len(tt.Parameters) > 0 {
			params := make([]types.ParameterType, len(tt.Parameters))
			copy(params, tt.Parameters)
			for i := range params {
				if params[i].Type != nil {
					params[i].Type = recur(params[i].Type)
				}
			}
			resolved.Parameters = params
		}
		if tt.ReturnType.Type != nil {
			resolved.ReturnType.Type = recur(tt.ReturnType.Type)
		}
		return &resolved
	default:
		return t
	}
}

// resolveType looks up an UnresolvedType name in the symbol table and returns
// the concrete declared type (e.g. *ConstrainedType, NamedStructType, DataType).
// All other type values are returned unchanged.
//
// If the UnresolvedType carries a usage-site allocation modifier (e.g. from
// `let n: shared Node`), it is applied on top of the declaration's default via
// types.WithAllocation after the name is resolved. The cache stores the base
// type (declaration-level allocation) so that allocation-annotated and
// unannotated references to the same name both benefit from it.
//
// Results are cached so that repeated resolutions of the same name only emit
// "unknown type" once per Check run.
func (tc *TypeChecker) resolveType(t types.Type, loc ast.Location) types.Type {
	resolved := tc.resolveTypeWith(t, loc, tc.resolveNameReporting)
	// Reporting entry only. A bound is a claim about a *written* instantiation, and
	// resolveTypeIfKnown exists precisely for the callers that must not report.
	if pt, isParam := resolved.(types.ParameterizedType); isParam {
		tc.checkGenericTypeBounds(pt, loc)
	}
	return resolved
}

// genericBoundReport keys one reported bound failure: the instantiation and the trait it
// failed, and **deliberately not the location**.
//
// One written `Bx<NoTag>` is resolved at every position that asks about the value, not only
// where it was written — the annotation, then each field read through it — and resolveType
// cannot tell a written instantiation from a re-resolved one. Keyed by location, a single
// mistake reported once per use. The instantiation is the mistake, so it is the key.
type genericBoundReport struct {
	name  string
	inst  string
	trait string
}

// checkGenericTypeBounds reports a type argument that does not satisfy the bound its
// parameter declares — `struct Bx<t: Tag>` instantiated at a type with no `Tag` impl.
//
// **The bound was parsed, stored and never read.** `<t: Tag>` is a real spelling, enforced
// on a *function* since before this (`checkGenericBounds` reports `lyra-E036` and renders it
// as `where t: Tag`), so the same syntax meant something on a `let` and nothing on a
// `struct`. That asymmetry is why this enforces rather than refusing the syntax: refusing
// would make one spelling legal in one declaration and illegal in the other, for a bound the
// language already knows how to check.
//
// `typeImplementsTraitWhy` is the same predicate the function side asks, so the two cannot
// drift about what satisfying a bound means, and the `because` clause carries a nested
// failure (an impl excluded by its own `where`) the outer name would not explain.
//
// **A type-variable argument is skipped.** Inside `struct Wrap<t> { b: Bx<t> }` the question
// is whether `Wrap`'s own `t` carries the bound, which is the enclosing declaration's
// business and not something this site has in hand — the function side reaches
// `tc.genericBounds` for it because a call knows its enclosing callable. Skipping errs
// toward silence, which is the right direction for a check being added to a language that
// already has programs in it.
func (tc *TypeChecker) checkGenericTypeBounds(pt types.ParameterizedType, loc ast.Location) {
	decl, ok := tc.symTable.LookupTypeFrom(pt.Name, loc)
	if !ok || decl == nil || len(decl.GenericParams) == 0 {
		return
	}
	for i, gp := range decl.GenericParams {
		if i < len(pt.TypeArguments) {
			tc.checkGenericArgumentKind(pt, decl, gp, pt.TypeArguments[i], loc)
		}
		if len(gp.Constraints) == 0 || i >= len(pt.TypeArguments) {
			continue
		}
		arg := pt.TypeArguments[i]
		if arg == nil {
			continue
		}
		if _, isVar := arg.(types.GenericType); isVar {
			continue
		}
		for _, traitName := range gp.Constraints {
			if _, known := tc.symTable.LookupTraitFrom(traitName, loc); !known {
				// An unknown trait in the bound is the declaration's problem and is
				// reported there; satisfying it here would turn one error into none.
				continue
			}
			ok, why := tc.typeImplementsTraitWhy(arg, traitName, nil)
			if ok {
				continue
			}
			key := genericBoundReport{name: pt.Name, inst: arg.String(), trait: traitName}
			if tc.boundReported[key] {
				continue
			}
			if tc.boundReported == nil {
				tc.boundReported = map[genericBoundReport]bool{}
			}
			tc.boundReported[key] = true
			because := ""
			if why != "" {
				because = " — " + why
			}
			tc.addErrorCode(loc, SeverityError, diag.CodeUnsatisfiedTraitBound,
				"%s: %s is instantiated at %s, which does not implement %s%s (required by `%s<%s: %s>`)",
				pt.Name, gp.Name, arg, traitName, because, decl.Name, gp.Name, traitName)
		}
	}
}

// checkGenericArgumentKind refuses a size for a type's type parameter (`Box<3>`) and a type for
// its `const` one (`Ring<i64, i64>`), which otherwise surface as a mismatch naming the type as
// written, with no word about why it can't be right.
func (tc *TypeChecker) checkGenericArgumentKind(pt types.ParameterizedType, decl *ast.TypeDeclStmt, gp ast.GenericParam, arg types.Type, loc ast.Location) {
	if arg == nil {
		return
	}
	if _, hole := arg.(types.HoleType); hole {
		return
	}
	_, isSize := arg.(types.ArraySize)
	if gp.IsConst == isSize {
		return
	}
	key := genericBoundReport{name: pt.Name, inst: arg.String(), trait: gp.Name}
	if tc.boundReported[key] {
		return
	}
	if tc.boundReported == nil {
		tc.boundReported = map[genericBoundReport]bool{}
	}
	tc.boundReported[key] = true
	if gp.IsConst {
		tc.addError(loc, SeverityError,
			"%s: %s is a `const` parameter and takes a size, not the type %s", decl.Name, gp.Name, arg)
		return
	}
	tc.addError(loc, SeverityError, "%s: %s is a type parameter and takes a type, not the size %s", decl.Name, gp.Name, arg)
}

// resolveNameReporting is resolveType's leaf: resolve the name, and say so when it
// cannot be resolved.
func (tc *TypeChecker) resolveNameReporting(tt types.UnresolvedType, loc ast.Location) types.Type {
	loc = tc.declaringSite(tt, loc)
	// **The cache is keyed by the resolved identity, not by the bare name.** Two
	// modules may each declare a private `Point`, and a module may declare its own
	// `Maybe` over the prelude's; keyed by name, whichever resolved first would
	// answer for every other module — the same hazard that kept the visibility check
	// below out of the cache when the key was a bare name.
	key := tc.symTable.TypeKey(tt.Name, loc)
	// **The import boundary is not checked here**, and that is deliberate as of 09/22.
	// It used to be, which made the rule a property of *this resolution path* rather than
	// of the language: a parameter and a local annotation were refused, while a return
	// type, a struct field and a `type` alias were not — they reach their types by other
	// routes, or lazily, or not at all. `checkWrittenTypeNames` (typechecker_modules.go)
	// asks the same question once over every written occurrence, so every position is
	// answered alike and none of them depends on who resolved what first.
	if cached, ok := tc.resolvedTypes[key]; ok {
		return types.WithAllocation(cached, tt.Allocation)
	}
	decl, ok := tc.symTable.LookupTypeFrom(tt.Name, loc)
	if ok {
		// A type named from another module must be exported. Checked here rather
		// than at each annotation site because every named type reaches its
		// declaration through this one function. Still deliberately *not* cached:
		// the cache is keyed by the resolved identity, which every module that can
		// see the declaration shares, and only the reference's own location says
		// whether this one may.
		//
		// Asked of `decl` — the declaration this reference resolved to — and not by
		// name: see declVisibility.
		tc.checkVisible(tc.declVisibility(tt.Name, decl, decl.IsPublic), loc)
	}
	if !ok {
		// A name that resolves to nothing here may still be *someone's* — a private
		// declaration in another module, which the key deliberately hides. Saying so
		// beats "unknown type", which reads as a typo.
		if tc.reportPrivateType(tt.Name, loc) || tc.reportQualifiedType(tt.Name, loc) {
			tc.resolvedTypes[key] = tt
			return tt
		}
		tc.addError(loc, SeverityError, "unknown type %q", tt)
		tc.resolvedTypes[key] = tt // cache unresolved itself so the error fires only once
		return tt
	}
	// A circular newtype resolves to its own *name* and no further. That is what makes
	// every newtype-stripping walk terminate: each one advances by resolving the base and
	// asking whether it is another ConstrainedType, so handing back an unresolved name
	// stops it. See checkNewtypeCycles for why guarding the walks individually is not the
	// fix — there are more than a dozen of them, and StripNewtype is used everywhere.
	if tc.circularNewtypes[tt.Name] {
		tc.resolvedTypes[key] = tt
		return tt
	}
	// **Resolve what the declaration holds, too.** One hop is not enough once
	// transparent aliases exist: `alias Point = Pt` registers `UnresolvedType{Pt}`,
	// so stopping here hands back a name rather than a type, and assignability
	// then rejects a perfectly good value with "cannot assign Pt to Point". Every
	// composite in the walk above already recurses for the same reason.
	//
	// A struct, data or tuple declaration is unaffected — the recursive call lands
	// on the walk's default and returns as-is — so this only walks alias chains,
	// which is exactly what it is for.
	if tc.resolvingTypes[key] {
		// `alias A = B` with `alias B = A`. Report once and hand back the unresolved
		// name: the caller's own diagnostic ("unknown type", a mismatch) then reads
		// normally, and, more to the point, we do not recurse until the stack ends
		// — the same failure the expression-level guard in inferExprType exists to
		// prevent, one level up in the type world.
		tc.addError(loc, SeverityError,
			"alias %q is circular: its definition leads back to itself", tt.Name)
		tc.resolvedTypes[key] = tt
		return tt
	}
	tc.resolvingTypes[key] = true
	// Resolve the declaration's own type **from the declaration's location**, not
	// from the reference's: an alias in module A pointing at A's private `Pt` is
	// A's to resolve, and continuing to ask as the referencing module would look
	// for a `Pt` that module cannot see. That change of location is why this recurses
	// through resolveType rather than through the walk's own `recur`.
	// **Stamp the declaration's own nested names before anything reads them.** A struct,
	// data or tuple declaration comes back from the walk above as it stands, its field
	// types still bare `UnresolvedType`s — and those names belong to *this* declaration's
	// module, not to whoever later walks the fields. Done in place on the declaration, so
	// every consumer sees it: this cache, the generic-instantiation path that copies
	// decl.Type, and the backend's own reads.
	tc.stampDeclaredNames(decl)
	resolved := tc.resolveType(decl.Type, decl.GetLocation())
	delete(tc.resolvingTypes, key)

	tc.resolvedTypes[key] = resolved
	return types.WithAllocation(resolved, tt.Allocation)
}

// declaringSite is where a type name should be resolved from: the declaration that wrote it,
// when stampNames gave it that declaration's key, and the reference's location otherwise.
//
// **A name inside a declaration belongs to the declaring module**, which is what the stamp
// records — and both resolution leaves ignored it, asking as the *use site* instead. So a
// constructor's payload was resolved from wherever it was matched: `W(i) => i.n` over a `data
// Wrap = W(Inner)` whose `Inner` is private to its module resolved `Inner` to nothing and
// refused `i.n`, and in a module declaring an `Inner` of its own resolved it to *that* one,
// giving `i` the wrong type (09/13). It had worked for a `pub` payload only because an
// exported type's key is the same from every module.
//
// The stamp is the lazy edge a declaration-site resolution needs: the payload stays a name,
// resolved when it is read, so a recursive `data` type does not unfold itself — which is how
// eagerly resolving payloads at the declaration had overflowed the stack.
func (tc *TypeChecker) declaringSite(tt types.UnresolvedType, loc ast.Location) ast.Location {
	if tt.Key == "" || tc.symTable == nil {
		return loc
	}
	if decl, ok := tc.symTable.LookupTypeByKey(tt.Key); ok && decl != nil {
		return decl.GetLocation()
	}
	return loc
}

// stampFields stamps a struct's fields or a union's members — both `[]StructField`.
func (tc *TypeChecker) stampFields(fields []types.StructField, loc ast.Location) []types.StructField {
	out := make([]types.StructField, len(fields))
	copy(out, fields)
	for i := range out {
		out[i].Type = tc.stampNames(out[i].Type, loc)
	}
	return out
}

// stampDeclaredNames records, on every type name written *inside* a declaration, which
// declaration that name means — `<module>::<name>`, as the declaring module resolves it
// (types.UnresolvedType.Key).
//
// A declaration's field types are the one place where the name and the code that reads it
// can belong to different modules: `pub struct Outer { xs: []Inner }` over a private
// `Inner` is resolved by whoever holds an `Outer`, and that module has no `Inner` — the
// backend crashed on exactly this, and would have picked the wrong declaration where the
// reader had an `Inner` of its own. Stamping is idempotent and runs once per declaration.
func (tc *TypeChecker) stampDeclaredNames(decl *ast.TypeDeclStmt) {
	if decl == nil || tc.symTable == nil || tc.stampedDecls[decl] {
		return
	}
	tc.stampedDecls[decl] = true
	decl.Type = tc.stampNames(decl.Type, decl.GetLocation())
}

// stampTraitSignatures stamps the names in each of a trait's method signatures as the trait's
// module resolves them (stampNames). A signature is read wherever the method is implemented
// or called — an impl's unannotated parameters take their types from it, and so does a call
// through a bound — and resolved from there, so `draw: (mut Self, Color, …)` named whichever
// `Color` the reader's module reached: none ("unknown type") in an impl whose module imported
// none, and with a second module exporting a `Color`, neither one ("cannot assign
// ui.draw.Color to Color"), the fallback to a program-wide export finding two (11/17).
func (tc *TypeChecker) stampTraitSignatures(trait *ast.TraitDeclStmt) {
	if tc.symTable == nil || tc.stampedTraits[trait] {
		return
	}
	tc.stampedTraits[trait] = true
	for i := range trait.Methods {
		if sig := trait.Methods[i].Signature; sig != nil {
			if stamped, ok := tc.stampNames(sig, trait.GetLocation()).(*types.LambdaType); ok {
				trait.Methods[i].Signature = stamped
			}
		}
	}
}

// stampNames walks a type and gives every UnresolvedType leaf the key `loc`'s module
// resolves it to, leaving one that already carries a key alone.
//
// It descends through the composites *and* through an aggregate's members, which
// resolveTypeWith deliberately does not: this is about the members.
//
// **A name imported under an alias is stamped with the declaration's own name too**
// (`declaredName`): a stamped name is resolved later from the declaring module
// (`declaringSite`), and read by the backend, both of which know `Box` and not the
// importer's `B`. Until 10/21 a field written `b: B` was "unknown type" at `Box`'s
// declaration. The alias is recorded as used (`AliasedTypeUses`), since lyra-W004 reads the
// stamped names and would no longer find it.
func (tc *TypeChecker) stampNames(t types.Type, loc ast.Location) types.Type {
	switch v := t.(type) {
	case types.UnresolvedType:
		if v.Key == "" {
			v.Key = tc.symTable.TypeKey(v.Name, loc)
			v.Name = tc.declaredName(v.Name, v.Key, loc)
		}
		return v
	case types.StaticArrayType:
		v.ElementType = tc.stampNames(v.ElementType, loc)
		return v
	case types.DynamicArrayType:
		v.ElementType = tc.stampNames(v.ElementType, loc)
		return v
	case types.WeakType:
		v.Inner = tc.stampNames(v.Inner, loc)
		return v
	case types.RawPointerType:
		v.Pointee = tc.stampNames(v.Pointee, loc)
		return v
	case types.TupleType:
		elements := make([]types.Type, len(v.Elements))
		for i, e := range v.Elements {
			elements[i] = tc.stampNames(e, loc)
		}
		v.Elements = elements
		return v
	case types.ParameterizedType:
		if v.Key == "" {
			v.Key = tc.symTable.TypeKey(v.Name, loc)
			v.Name = tc.declaredName(v.Name, v.Key, loc)
		}
		args := make([]types.Type, len(v.TypeArguments))
		for i, a := range v.TypeArguments {
			args[i] = tc.stampNames(a, loc)
		}
		v.TypeArguments = args
		return v
	case types.NamedStructType:
		v.Fields = tc.stampFields(v.Fields, loc)
		return v
	case types.UnionType:
		v.Members = tc.stampFields(v.Members, loc)
		return v
	case types.AnonymousStructType:
		v.Fields = tc.stampFields(v.Fields, loc)
		return v
	case types.DataType:
		constructors := make([]types.DataTypeConstructor, len(v.Constructors))
		copy(constructors, v.Constructors)
		for i := range constructors {
			params := make([]types.Type, len(constructors[i].Params))
			for j, p := range constructors[i].Params {
				params[j] = tc.stampNames(p, loc)
			}
			constructors[i].Params = params
		}
		v.Constructors = constructors
		return v
	case *types.ConstrainedType:
		// Held by pointer and shared with every reference, so a copy is stamped rather
		// than the declaration's own value — the reason resolveTypeWith copies a
		// *LambdaType too.
		stamped := *v
		stamped.Type = tc.stampNames(v.Type, loc)
		return &stamped
	case *types.LambdaType:
		stamped := *v
		params := make([]types.ParameterType, len(v.Parameters))
		copy(params, v.Parameters)
		for i := range params {
			params[i].Type = tc.stampNames(params[i].Type, loc)
		}
		stamped.Parameters = params
		stamped.ReturnType.Type = tc.stampNames(v.ReturnType.Type, loc)
		return &stamped
	default:
		return t
	}
}

// declaredName is the name the declaration `key` names was declared under — `written`
// itself unless `written` is an import alias (recorded as used in loc's file), or `key`
// names no declaration.
func (tc *TypeChecker) declaredName(written, key string, loc ast.Location) string {
	decl, ok := tc.symTable.LookupTypeByKey(key)
	if !ok || decl == nil || decl.Name == written {
		return written
	}
	if tc.aliasedTypeUses[loc.File] == nil {
		tc.aliasedTypeUses[loc.File] = map[string]bool{}
	}
	tc.aliasedTypeUses[loc.File][decl.Name] = true
	return decl.Name
}

// AliasedTypeUses maps a file to the declared names of the types it wrote under an import
// alias inside a declaration, which stamping replaced (stampNames), and of those it called a
// function through, which the call's rewrite replaced (noteTypeNameUse) — uses lyra-W004 can
// no longer see in the source it reads.
func (tc *TypeChecker) AliasedTypeUses() map[string]map[string]bool { return tc.aliasedTypeUses }

// ConstructorTypeUses maps a file to the declared names of the data types whose constructors
// it used — `Pen(3)`, `Eraser`, `Pen(n) =>` — which name the type nowhere. An import listing
// only the type (`import shapes.{ Tool }`) is what admits them, so lyra-W004 must count them
// as its use: until 11/13 it called `Tool` unused, and removing it left `Pen` undefined.
func (tc *TypeChecker) ConstructorTypeUses() map[string]map[string]bool {
	return tc.constructorTypeUses
}

// resolveTypeIfKnown resolves an UnresolvedType only when the name is actually
// in the symbol table, returning t unchanged and emitting no diagnostic when it
// is not found. Use this instead of resolveType when the caller must not produce
// a duplicate "unknown type" diagnostic (e.g. the return-type annotation in
// checkLambdaBody, where the parameter-annotation pass may have already emitted
// the error or where the caller intends to report a different error).
// loc is the *referencing* location, for the same reason resolveType takes one: which
// declaration a name means depends on which module is asking, so a name-only resolution
// silently picks another module's type when two declare one privately.
func (tc *TypeChecker) resolveTypeIfKnown(t types.Type, loc ast.Location) types.Type {
	return tc.resolveTypeWith(t, loc, tc.resolveNameIfKnown)
}

// resolveNameIfKnown is resolveTypeIfKnown's leaf: the quiet counterpart, which
// reports nothing and — unlike the reporting leaf — does not follow an alias chain
// or write the cache. It answers with what the declaration holds, or the name itself.
func (tc *TypeChecker) resolveNameIfKnown(tt types.UnresolvedType, loc ast.Location) types.Type {
	loc = tc.declaringSite(tt, loc)
	key := tc.symTable.TypeKey(tt.Name, loc)
	if cached, ok := tc.resolvedTypes[key]; ok {
		return types.WithAllocation(cached, tt.Allocation)
	}
	if decl, ok := tc.symTable.LookupTypeFrom(tt.Name, loc); ok {
		return types.WithAllocation(decl.Type, tt.Allocation)
	}
	return tt
}

// inferExprType returns the type of expr, or nil if it cannot be determined yet.
//
// Every non-nil result is cached in the TypeTable before returning, so a later
// pass (e.g. codegen) can look up any expression's type via typeTable.Get
// without having to re-run inference — previously only some expression kinds
// were cached (whichever case happened to call tc.typeTable.Set itself), so a
// node like the bare literal `1` in `1 + 2` used directly as a lambda's
// single-expression body had no entry at all. Caching is safe to do
// unconditionally here: TypeTable.Set is a plain overwrite, so any later
// explicit Set elsewhere (promoting an untyped literal to its default,
// recording an annotation's resolved type) still wins — it just runs after
// this and replaces the value.
// **Cycle guard.** A binding whose type must be inferred from its initializer can
// reach itself: `let f = f(1)` and the mutual `let a = b(1); let b = a(1)` both send
// inferIdentifierCall into inferExprType(decl.Value), which comes straight back. That
// recursed until the Go stack was exhausted and the *process died* — `lyrac` printing a
// runtime traceback, and, since this is the shared driver pipeline, `lyra-lsp`
// disappearing mid-keystroke, which is exactly when a half-written cycle exists.
//
// The guard lives here rather than in the call path that happened to expose it, because
// the cycle is a property of the graph and not of any one route through it: the crash was
// first seen through error recovery on a curried call, and only later reduced to a
// two-line program with no syntax error at all. Anything that re-enters the same
// expression node is caught, whatever the shape.
//
// The cache cannot serve as the guard — it is populated *after* the recursive call
// returns, so a cycle never sees an entry. Marking in-progress on the way *in* is the
// whole trick.
func (tc *TypeChecker) inferExprType(expr ast.Expression) types.Type {
	if expr == nil {
		return nil
	}
	// Check the side table first — a prior check may have already resolved this.
	if t, ok := tc.typeTable.Get(expr); ok {
		return t
	}
	if tc.inferring[expr] {
		// Re-entered while still computing. Return nil ("cannot be determined yet"),
		// which every caller already handles — the diagnostic is reported by whoever
		// owns the cycle (checkVarDecl, which knows the binding's name), not here,
		// where the node in hand is an arbitrary point on the loop.
		return nil
	}
	tc.inferring[expr] = true
	defer delete(tc.inferring, expr)
	if tc.typeTable.IsDefault(expr) {
		defer tc.inDeclaringModule(expr)()
	}

	t := tc.inferExprTypeUncached(expr)
	if t != nil {
		tc.typeTable.Set(expr, t)
	}
	return t
}

// inferExprTypeUncached computes expr's type via the dispatch switch below,
// without consulting or populating the cache — that happens once, in
// inferExprType, the only entry point callers (including the cases in this
// switch, recursing into sub-expressions) should use.
func (tc *TypeChecker) inferExprTypeUncached(expr ast.Expression) types.Type {
	switch e := expr.(type) {
	case *ast.IntegerLiteralExpr:
		return e.GetType()
	case *ast.FloatLiteralExpr:
		return e.GetType()
	case *ast.StringLiteralExpr:
		return e.GetType()
	case *ast.BooleanLiteralExpr:
		return e.GetType()
	case *ast.NullPtrExpr:
		// The untyped placeholder. A context overwrites it in propagateExpected;
		// what is left untouched by the time checkUnpinnedNullPtrs runs is
		// lyra-E069.
		return e.GetType()
	case *ast.CharacterLiteralExpr:
		return e.GetType()
	case *ast.ArrayLiteralExpr:
		return tc.inferArrayLiteralType(e)
	case *ast.ArrayRepeatExpr:
		return tc.inferArrayRepeatType(e)
	case *ast.FunctionCallExpr:
		if t := tc.inferTypeConversion(e); t != nil {
			return t
		}
		return tc.inferFunctionCallExpr(e)
	case *ast.LambdaExpr:
		return tc.inferLambdaExprType(e)
	case *ast.MemberExpr:
		return tc.inferMemberExprType(e)
	case *ast.TupleIndexExpr:
		return tc.inferTupleIndexExprType(e)
	case *ast.TryExpr:
		return tc.inferTryExpr(e)
	case *ast.NegationExpr:
		return tc.inferNegationExpr(e)
	case *ast.BitwiseNotExpr:
		return tc.inferBitwiseNotExpr(e)
	case *ast.StructInstanceExpr:
		return tc.inferStructInstanceExpr(e)
	case *ast.AnonymousStructInstanceExpr:
		return tc.inferAnonymousStructInstanceExpr(e)
	case *ast.NotBooleanExpr:
		tc.checkNotBooleanExpr(e)
		return types.PrimitiveType{Name: types.Boolean}
	case *ast.BooleanBinaryOpExpr:
		tc.checkBooleanBinaryOpExpr(e)
		// `<=>` is the one operator on this node whose result is not `bool`.
		if e.Operator == ast.BooleanBinaryOpSpaceship {
			return tc.orderingType(e.GetLocation())
		}
		return types.PrimitiveType{Name: types.Boolean}
	case *ast.BlockExpr:
		return tc.inferBlockType(e)
	case *ast.ArrayCompExpr:
		return tc.inferArrayCompType(e)
	case *ast.YieldExpr:
		return tc.checkYieldExpr(e)
	case *ast.YieldFromExpr:
		return tc.checkYieldFromExpr(e)
	case *ast.IfExpr:
		return tc.checkIfExpr(e, true)
	case *ast.MatchExpr:
		return tc.checkMatchExpr(e, true)
	case *ast.UnsafeBlockExpr:
		// An `unsafe` block is its body: it changes what is *permitted* inside it
		// (E011's policy), never what anything means or produces.
		prev := tc.inUnsafe
		tc.inUnsafe = true
		defer func() { tc.inUnsafe = prev }()
		return tc.inferExprType(e.Body)
	case *ast.AddressOfExpr:
		return tc.inferAddressOf(e)
	case *ast.DerefExpr:
		return tc.inferDeref(e)
	case *ast.MathBinaryOpExpr:
		return tc.inferMathBinaryExpr(e)
	case *ast.MathAssignOpExpr:
		// A compound assignment (`i += 1`) is a statement-like expression: it
		// mutates its target and yields no usable value. It reaches inferExprType
		// (rather than checkExpressionStmt's dedicated case) when it sits in value
		// position — a block's last statement. Void
		// is the right "no value" result; a caller that needs a real value (e.g. a
		// non-void function body) then correctly fails the assignability check.
		tc.checkMathAssignOp(e)
		return types.VoidType{}
	case *ast.StringConcatExpr:
		return tc.inferStringConcatExpr(e)
	case *ast.RegexLiteralExpr:
		// A regex *value* is not implemented (lyra-E052). This used to validate the
		// pattern's syntax and hand back the built-in `regex` type — a type nothing
		// else in the compiler read, and which no annotation can even name (a
		// lowercase type name parses as a type *variable*, so `(re: regex)` declares
		// one called `regex`). The value then died in the backend as
		// `expression lowering not implemented`.
		//
		// The syntax validation goes with it *here* rather than being reported
		// alongside the refusal: the construct has no meaning at all, so a second
		// error about the pattern's contents is the E011-and-E001 double report
		// again. It stays exactly where it does real work — `where pattern(r"…")`,
		// which compiles the pattern at type-check time (checkConstrainedTypeDecl)
		// and is unaffected by any of this.
		tc.addErrorCode(e.GetLocation(), SeverityError, diag.CodeRegexValuesNotImplemented,
			"a regex value is not implemented: a regex literal can only be used in a "+
				"`where pattern(...)` constraint or as a `match` pattern on a string scrutinee")
		return nil
	case *ast.InterpolatedStringExpr:
		return tc.inferInterpolatedStringExpr(e)
	case *ast.DataConstructorExpr:
		// Resolve the data type that owns this constructor so that the type of
		// a data-constructor expression (e.g. `Some 42`) is the enclosing
		// DataType (e.g. `Maybe`), not nil.
		if dt, ok := tc.findDataTypeByConstructor(e.Constructor, e.GetLocation()); ok {
			return dt
		}
		// Not a constructor, so the collector's reading of this PascalCase name was
		// wrong — a type, a trait, or a name that does not exist. Say so here rather
		// than answering a silent nil: every consumer of that nil reported nothing
		// either, which is how `Rng.seeded(42)` reached the backend. See
		// typechecker_typename_value.go.
		tc.reportUnresolvedConstructor(e)
		return nil
	case *ast.TupleLiteralExpr:
		return tc.inferTupleLiteralExpr(e)
	case *ast.IndexExpr:
		return tc.inferIndexExpr(e)
	case *ast.RangeExpr:
		return tc.inferRangeExpr(e)
	case *ast.ForInLoopExpr:
		return tc.checkForInLoopExpr(e)
	case *ast.LoopExpr:
		return tc.checkLoopExpr(e)
	case *ast.NullCoalescingExpr:
		return tc.inferNullCoalescingExpr(e)
	case *ast.SizeofExpr:
		tc.resolveType(e.Type, e.GetLocation())
		return types.PrimitiveType{Name: types.UInt64}
	case *ast.IdentifierExpr:
		// A parameter or pattern binding (installed by withParamScope and
		// withPatternBindings) — unless a `let`/`var`/`for` binding declared inside
		// it is in effect here, which shadows it (name_resolution.go).
		if t, ok := tc.paramTypes[e.Name]; ok && tc.paramAt(e.Name, e.GetLocation()) {
			tc.typeTable.Set(e, t)
			if tc.constParams[e.Name] {
				tc.typeTable.MarkConstParam(e)
			}
			return t
		}
		sym, ok := tc.lookupAt(e.Name, e.GetLocation())
		if !ok {
			tc.addError(e.GetLocation(), SeverityError, "undefined identifier %q%s", e.Name, tc.unimportedHint(e.Name, e.GetLocation()))
			return nil
		}
		// Sequential rebinding: inside `let x = x + 1`, the name `x` resolves in
		// scope to the declaration being initialized (the collector overwrote the
		// prior binding). Redirect that self-reference to the prior binding so it
		// reads the previous value's type, not this not-yet-typed one.
		if vd, ok := sym.(*ast.VarDeclStmt); ok && vd == tc.currentVarDecl && vd.Shadows != nil {
			sym = vd.Shadows
		}
		// An overloaded name used as a *value* rather than called. There is no receiver
		// to pick a member with, and the members have different signatures, so there is
		// no one type to hand back — `let f = unwrap_or` cannot mean anything until the
		// receiver is known.
		if set, ok := sym.(*ast.OverloadSet); ok {
			tc.addError(e.GetLocation(), SeverityError,
				"%s is overloaded on its receiver (%s), so it has no single type — call it on a receiver rather than referring to it on its own",
				set.Name, overloadReceiverTypes(set))
			return nil
		}
		if v, ok := sym.(*ast.VarDeclStmt); ok {
			var t types.Type
			if v.Value != nil {
				if cached, ok := tc.typeTable.Get(v.Value); ok {
					t = cached
				}
			}
			// A binding read before its declaration has been checked — a module-level `var`
			// below the functions using it, the order the house style asks for — has only
			// its annotation, as written: `[]Thing` with `Thing` a bare name. Answered
			// unresolved, it met the resolved type everywhere it flowed, and `-> []Thing =>
			// list` was refused as "expected DynamicArray<Thing>, got DynamicArray<Thing>"
			// (10/11, std.game). Resolved here as checkVarDecl will resolve it — at the
			// declaration's own site, quietly, since an unknown name is the declaration's
			// to report.
			if t == nil && v.Type != nil {
				t = tc.resolveTypeIfKnown(v.Type, v.Location)
			}
			// The same, unannotated: `var shown = false` below the functions reading it had
			// no type at all above its declaration, and an expression around the read went
			// untyped with it — `shown = shown || buttons != 0` left the `0` beside a `u16`
			// to the backend's default, a width mismatch at code generation, and `"${shown}"`
			// an interpolation segment with no type (10/13, std.game's on-screen pad). A
			// literal's type is its own, wherever it is asked, so it is inferred here as the
			// declaration will infer it; anything else waits for an annotation.
			if t == nil && v.Type == nil && isPlainLiteral(v.Value) {
				t = tc.inferExprType(v.Value)
			}
			// Anything else unannotated is checked now, out of order, as a callee below its
			// caller is: `let sheet = Sheet { … }` below the function reading it had no
			// type there, so the read went unrecorded and ownership — which asks the
			// recorded type whether a value is managed — stored it into a construction
			// without a retain. Two such constructions freed the global's array twice
			// (10/19, bindings.imgui.ui's components).
			if t == nil && v.Type == nil {
				t = tc.forceCheckValue(v)
			}
			// A function *referred to* before its declaration has been checked — passed
			// as a value to a call above it in the file, the order the house style asks
			// for — has no recorded type yet, and answering nil here failed the callee's
			// solve as "cannot infer type variable t" (09/08). Its signature is built
			// from the declaration alone, exactly as the call path does
			// (inferIdentifierCall → lambdaSignature), so order does not decide whether
			// `xs.filter(keep)` can see what `keep` takes.
			if t == nil {
				if lambda, isLambda := v.Value.(*ast.LambdaExpr); isLambda {
					t = tc.lambdaSignature(lambda)
				}
			}
			if t != nil {
				tc.typeTable.Set(e, t)
			}
			return t
		}
		if _, ok := sym.(*ast.DestructuringDeclStmt); ok {
			// The collector registers each destructured name as a placeholder
			// pointing at its declaration; a successful destructuring overwrites it
			// with a typed VarDeclStmt (checkDestructuringDecl). A remaining
			// placeholder means the destructuring never bound this name with a type
			// (e.g. arity mismatch / non-destructurable scrutinee), so the name is
			// effectively undefined.
			tc.addError(e.GetLocation(), SeverityError, "undefined identifier %q%s", e.Name, tc.unimportedHint(e.Name, e.GetLocation()))
			return nil
		}
		// A lambda's parameter is in scope, but has a type only once an annotation or the
		// lambda's context gives it one (paramTypes, above). Reaching here, nothing did:
		// `let at = (p) => p.w + 1`. That is the parameter's to report, once — "undefined
		// symbol" at each use named a declared name as missing (10/26).
		if p, ok := sym.(*ast.Parameter); ok && p.Type == nil {
			tc.reportUninferredParameter(p, e.Name)
			return nil
		}
		tc.addError(e.GetLocation(), SeverityError, "undefined symbol %q", e.Name)
		return nil
	}
	if sp, ok := expr.(*ast.SpreadExpr); ok {
		// Reached only *outside* an array literal — inferArrayLiteralType consumes a
		// spread element itself and never asks for its type as a value. A spread has no
		// type of its own: it stands for zero or more elements of a surrounding list, and
		// only an array literal has one.
		tc.addErrorCode(sp.GetLocation(), SeverityError, diag.CodeSpreadOutsideArray,
			"a spread `...` is only valid inside an array literal")
		return nil
	}
	tc.addError(expr.GetLocation(), SeverityError, "unknown expression type %q", expr.GetName())
	return nil
}

// promoteToDefault converts an untyped literal type to its default concrete type:
//   - UntypedInt / UntypedSignedInt → i64
//   - UntypedFloat                 → f64
//   - StaticArrayType              → promote element type recursively
//
// All other types are returned unchanged.
func promoteToDefault(t types.Type) types.Type {
	switch v := t.(type) {
	case types.PrimitiveType:
		switch v.Name {
		case types.UntypedInt, types.UntypedSignedInt:
			return types.PrimitiveType{Name: types.Int64}
		case types.UntypedFloat:
			return types.PrimitiveType{Name: types.Float64}
		}
	case types.StaticArrayType:
		// Promote the element type so that e.g. #[1, 2, 3] (UntypedInt elements)
		// becomes StaticArrayType{int, 3} when there is no annotation.
		v.ElementType = promoteToDefault(v.ElementType)
		return v
	case types.DynamicArrayType:
		// …and `[1, 2, 3]`, which is a `[]T` whenever it is not spelled `#[…]`.
		v.ElementType = promoteToDefault(v.ElementType)
		return v
	case types.TupleType:
		// An anonymous tuple keeps untyped element leaves (see
		// inferTupleLiteralExpr); with no narrowing context they settle to their
		// defaults here — `(1, 2)` → `(i64, i64)`. Build a fresh slice so the
		// shared Elements backing array of any recorded copy isn't mutated.
		promoted := make([]types.Type, len(v.Elements))
		for i, el := range v.Elements {
			promoted[i] = promoteToDefault(el)
		}
		v.Elements = promoted
		return v
	}
	return t
}

// inferTypeConversion handles calls of the form `TypeName(expr)` where TypeName
// is a concrete numeric primitive — or `string`/`bool`, the two identity-only
// targets that exist as the newtype read-out spelling. Returns nil for ordinary
// function calls.
// stripNewtypeResolving removes every newtype wrapper from t, resolving at each step.
//
// `types.StripNewtype` alone is not enough anywhere a *declared* type can appear, for two
// reasons that compound. A binding's type may arrive as the bare declared name rather than a
// resolved `*ConstrainedType` — which is how a pattern-bound `d: Meters` reached the
// conversion check and was refused — and a **generic** newtype's base is a
// `ParameterizedType` that has to be resolved before the next wrapper underneath it is
// visible, so `type Outer<t> = Inner<t>` over `type Inner<t> = []t` stops one layer
// short.
//
// Resolution is the quiet variant: a name this cannot resolve is reported by whatever is
// asking, not here.
func (tc *TypeChecker) stripNewtypeResolving(t types.Type, loc ast.Location) types.Type {
	for i := 0; t != nil && i < 32; i++ {
		resolved := tc.resolveTypeIfKnown(t, loc)
		ct, isCT := resolved.(*types.ConstrainedType)
		if !isCT {
			return resolved
		}
		t = ct.Type
	}
	// A cycle among newtype bases is refused by checkNewtypeCycles before anything reaches
	// here; the bound is a backstop so a hole there cannot hang the typechecker.
	return t
}

func (tc *TypeChecker) inferTypeConversion(call *ast.FunctionCallExpr) types.Type {
	ident, ok := call.Function.(*ast.IdentifierExpr)
	if !ok {
		return nil
	}
	targetType, isNumericTarget := numericPrimitiveByName(ident.Name)
	if !isNumericTarget {
		if targetType, ok = identityConversionTargetByName(ident.Name); !ok {
			return nil
		}
	}
	if len(call.Arguments) != 1 {
		tc.addError(call.GetLocation(), SeverityError,
			"%s: type conversion requires exactly 1 argument, got %d", ident.Name, len(call.Arguments))
		return targetType
	}
	argType := tc.inferExprType(call.Arguments[0])
	if argType == nil {
		return targetType
	}
	// A conversion looks through a newtype on its operand (08/12): `i64(c)` for
	// `type Cents = i64` is the read-out spelling lyra-E047 requires — an identity
	// at runtime, exactly as the constructor is in the other direction — and a
	// non-identity target behaves as it would on the bare base, so `u8(cents)` is
	// admitted or refused by the same rules as `u8(plain_i64)`. Resolved as it strips,
	// since a chained newtype's base is stored as a name.
	//
	// **Resolved on the way in too**, and that was the bug: the loop resolved every base
	// after the first but took the operand's own type as it came, and a *pattern*-bound
	// binding arrives as the bare name. So `i64(d)` was accepted for `let d: Meters` and
	// for `l.d`, and refused — *"cannot convert Meters to i64"* — for the `d` in
	// `match l { { d, n } => i64(d) }` or `let { d, n } = l`. That is the read-out spelling
	// lyra-E047 names as the fix, rejected in two of the four places it can be written.
	argType = tc.stripNewtypeResolving(argType, call.GetLocation())
	// The identity-only targets: `string(x)` and `bool(x)` read a newtype over them
	// back out, and do nothing else — no stringification, no truthiness. Anything
	// whose stripped type is not already the target is refused, naming that.
	if !isNumericTarget {
		if !types.TypesEqual(argType, targetType) {
			tc.addError(call.GetLocation(), SeverityError,
				"cannot convert %s to %s: `%s(...)` only reads a value of that type — or a `type` declared over it — back out",
				argType, ident.Name, ident.Name)
		}
		return targetType
	}
	// `rune` converts to and from the *integer* types, and only those: a code point
	// is an i32 index into Unicode, so widening/narrowing it against an integer is
	// meaningful, while a float code point is not. This is the escape hatch that
	// makes classification arithmetic expressible (`i32(c) - i32('0')`) without
	// making `rune` itself numeric — it has no arithmetic of its own, so the
	// conversion is where the intent is written down (the same split Rust draws for
	// `char`).
	if tc.checkFixedConversion(call, ident.Name, argType, targetType) {
		return targetType
	}
	if isRuneType(argType) || isRuneType(targetType) {
		bothRunes := isRuneType(argType) && isRuneType(targetType)
		toInt := isRuneType(argType) && isIntType(targetType)
		fromInt := isIntType(argType) && isRuneType(targetType)
		if !bothRunes && !toInt && !fromInt {
			tc.addError(call.GetLocation(), SeverityError,
				"cannot convert %s to %s: `rune` converts only to and from the integer types", argType, ident.Name)
		}
		return targetType
	}
	if !types.IsNumeric(argType) {
		tc.addError(call.GetLocation(), SeverityError,
			"cannot convert %s to %s", argType, ident.Name)
		// Return targetType so the caller knows this is a type-conversion expression
		// and doesn't fall through to inferFunctionCallExpr (which would emit a
		// spurious "undefined function" error for the type name).
		return targetType
	}
	if isFloatType(argType) && isIntType(targetType) {
		tc.addError(call.GetLocation(), SeverityError,
			"cannot convert %s to %s: use floor(), ceil(), or round() to convert explicitly", argType, ident.Name)
		return targetType
	}
	// **Float→float narrowing is allowed**, and a compile-time constant that overflows
	// the target is refused — the same shape as the integer rule directly below, which
	// is the point: `u8(x)` truncates and is permitted while `u8(256)` is not.
	//
	// It was refused outright until 09/10, and the reason that was wrong is worth
	// keeping. The float→**int** error above names `floor`/`ceil`/`round` because
	// rounding *mode* is a real choice; f64→f32 has no such choice, since IEEE
	// specifies round-to-nearest-even, so a named conversion here would disambiguate
	// nothing. And the old message named no way forward at all: every raylib
	// coordinate is f32 while `elapsed()` is f64, so a clock-driven animation could
	// not be written — `examples/raylib/shapes.lyra` counts frames because of it.
	//
	// Precision loss itself is **not** refused, for a constant or anything else:
	// `f32(0.1)` is exactly what the narrower type is for. What is refused is a value
	// silently becoming infinity, which is the surprise worth a diagnostic.
	//
	// The range test is **not** guarded on the source being wider, and that is the half
	// that took a probe to get right: an untyped float literal has no precision rank at
	// all (`floatPrecision` answers 0 for `untyped_float`), so a guard written the
	// obvious way skips `f32(1.0e40)` — the exact expression it exists for. That one
	// has silently produced `inf` since floats landed, and still did after the first
	// version of this check, which is why the test for it asserts the error rather than
	// asserting that narrowing compiles.
	if toP, ok := targetType.(types.PrimitiveType); ok && isAnyConcreteFloat(toP.Name) {
		if v, isConst := floatLiteralValue(call.Arguments[0]); isConst && !floatFitsInType(v, toP.Name) {
			tc.addError(call.GetLocation(), SeverityError,
				"cannot convert %v to %s: literal value is out of range and would become infinity",
				v, ident.Name)
			return targetType
		}
	}
	// Integer→integer conversion of a compile-time constant that does not fit the
	// target (e.g. u8(256), i8(300), u8(-1)). This makes lossy int conversions
	// loud for the constant case, matching the float-narrowing error above.
	// Non-constant int narrowing is deferred to a future value-range pass, the
	// same scope limit checkLiteralRange already has.
	if toP, ok := targetType.(types.PrimitiveType); ok && isAnyConcreteInt(toP.Name) && isIntType(argType) {
		// A large-unsigned literal (Unsigned) fits only u64: its true magnitude
		// exceeds int64, so extractIntLiteralValue's int64 bit pattern (negative)
		// would otherwise be read as fitting a signed target. Check it against the
		// magnitude and report that magnitude.
		if lit, ok := call.Arguments[0].(*ast.IntegerLiteralExpr); ok && lit.Unsigned {
			// A large-unsigned literal (magnitude in (int64max, u64max]) fits u64
			// and — being non-negative and wider — u128 too. Every other integer
			// target is out of range for it.
			if toP.Name != types.UInt64 && toP.Name != types.UInt128 {
				tc.addError(call.GetLocation(), SeverityError,
					"cannot convert %d to %s: literal value is out of range", lit.UnsignedValue(), ident.Name)
			}
			return targetType
		}
		if value, isConst := extractIntLiteralValue(call.Arguments[0]); isConst && !integerFitsInType(value, toP.Name) {
			tc.addError(call.GetLocation(), SeverityError,
				"cannot convert %d to %s: literal value is out of range", value, ident.Name)
			return targetType
		}
	}
	return targetType
}

func (tc *TypeChecker) inferMathBinaryExpr(expr *ast.MathBinaryOpExpr) types.Type {
	left := tc.inferExprType(expr.Left)
	right := tc.inferExprType(expr.Right)

	if left == nil || right == nil {
		return nil
	}

	// A user type may give the operator a meaning, through a trait method named for it
	// (`(_+_)`). Tried before the numeric rule and never *instead* of it: dispatch
	// refuses a primitive receiver outright, so `1 + 1` is a machine add whatever impls
	// a program declares. See typechecker_operator_overload.go.
	if result, handled := tc.dispatchBinaryOperator(expr, left, right); handled {
		return result
	}

	if !types.IsNumeric(left) || !types.IsNumeric(right) {
		tc.addError(expr.GetLocation(), SeverityError,
			"operator %s: operands must be numeric, got %s and %s", expr.Operator, left, right)
		return nil
	}

	// Bitwise and shift operators are integers-only. A float has no meaningful bit
	// operation short of reinterpreting its IEEE representation, which is exactly
	// the sort of platform-shaped behaviour the fixed-width primitives exist to
	// keep out; the explicit spelling for that is a conversion, not an operator.
	if expr.Operator.IsBitwise() {
		if !isIntegerOperand(left) || !isIntegerOperand(right) {
			tc.addError(expr.GetLocation(), SeverityError,
				"operator %s: operands must be integers, got %s and %s", expr.Operator, left, right)
			return nil
		}
	}

	// A shift's right operand is a *distance*, not a value in the left operand's
	// domain, so the two are not unified the way `+`'s are: the result is the left
	// operand's type and the count is typed independently (any integer will do).
	// Requiring both sides to match would reject `x << n` for a `u32` counter over
	// a `u8` value, which is a conversion that buys nothing — the count is not
	// stored anywhere, and the backend narrows it to the shifted width regardless.
	// This matches Rust/Go/C; the trap for an out-of-range count is what makes it
	// safe (see trap.go's shift-amount check).
	if expr.Operator.IsShift() {
		tc.checkBranchOperands("operator "+string(expr.Operator), expr, left, true)
		tc.propagateOperandType(expr.Left, left)
		tc.typeTable.Set(expr, left)
		return left
	}

	if expr.Operator == ast.MathBinaryOpDiv || expr.Operator == ast.MathBinaryOpRem || expr.Operator == ast.MathBinaryOpRemFloor {
		if isLiteralZero(expr.Right) {
			tc.addError(expr.Right.GetLocation(), SeverityError,
				"operator %s: division by zero", expr.Operator)
			return nil
		}
	}

	result := numericResultType(left, right)
	if result == nil {
		tc.addError(expr.GetLocation(), SeverityError,
			"operator %s: incompatible types: %s and %s", expr.Operator, left, right)
		return nil
	}
	tc.floatifyUntypedIntOperands(result, expr.Left, expr.Right)

	// Context-directed literal-width inference: if the operation resolved to a
	// concrete numeric type (e.g. one operand was `i8`, the other an untyped
	// literal), push that width down into any untyped literal leaves so the
	// backend can lower them at the right width instead of the i64 default.
	tc.checkBranchOperands("operator "+string(expr.Operator), expr, result, true)
	tc.propagateOperandType(expr.Left, result)
	tc.propagateOperandType(expr.Right, result)

	return result
}

// propagateOperandType pushes a binary op's result type down onto an operand's
// untyped literal leaves — but skips an operand that already *is* that type. Such
// an operand is a nested arithmetic node whose own (bottom-up) inference already
// propagated the same width through its subtree, so re-descending it repeats that
// walk at every level of a chain — quadratic in the chain's length (the measured
// hot spot on long flat `a + b + … + z` expressions). A leaf or a not-yet-typed
// operand is narrowed as before. This guard is deliberately here and not in
// propagateExpectedType itself: the annotation sites (`checkVarDecl` et al.) set the
// value node's type to the annotation *before* narrowing, so they must re-descend.
func (tc *TypeChecker) propagateOperandType(operand ast.Expression, result types.Type) {
	if cur, ok := tc.typeTable.Get(operand); ok {
		if cp, ok := cur.(types.PrimitiveType); ok {
			if rp, ok := result.(types.PrimitiveType); ok && cp.Name == rp.Name {
				return
			}
		}
	}
	tc.propagateExpectedType(operand, result)
}

// propagateExpectedType pushes a context ("expected") type down onto the value that
// must take it — both of the facts a value in that position cannot determine for
// itself:
//
//   - The **width** of its untyped integer/float literal leaves, recorded in the
//     TypeTable in place of the untyped default. Bottom-up inference already computes
//     each expression's result type, but leaves an untyped literal (`5`, `3`) recorded
//     as untyped_int until a context — an annotation, a concrete sibling operand, a
//     declared return type, a parameter — fixes its width. The backend reads these
//     recorded widths, so without this a mixed-width expression like `i8(x) < 3`
//     would leave `3` as i64.
//   - The **allocation flavor** of its construction leaves (today only `shared`): a
//     construction has no flavor of its own — `Node { v: 2 }` is inline or heap-boxed
//     depending on what it is used *as* — so the context's `shared` is stamped onto
//     each data constructor, struct instance, tuple literal and array construction
//     the walk reaches (stampSharedConstruction), and the backend heap-boxes those.
//
// Width and flavor were two walks until 08/27 (propagateExpectedType and
// propagateAllocation), called pairwise at each context site — and the pairing is
// what drifted: the argument context got the width call without the flavor one (a
// segfault, 08/26), and the flavor walk received only a *modifier*, a lossy
// projection of the expected type, so an array's element flavor needed a side channel
// through the recorded type and never reached a construction inside a `match` arm at
// all. One walk over the full expected type closes both structurally: a new context
// site is one call, and every position the recursion reaches carries the flavor of
// the expected type at that position.
//
// The width half recurses only through width-preserving arithmetic (`+ - * / % %%`
// and unary `-`), where an operand's width equals the result's, and stops at anything
// with its own independent type (identifiers, calls, conversions) — a conversion like
// `i8(x)` is exactly the boundary where a new width begins. A nil expected type, or
// one that is neither an aggregate shape nor a concrete numeric primitive, pushes no
// widths; a leaf that is already concretely typed is left alone.
func (tc *TypeChecker) propagateExpectedType(expr ast.Expression, expected types.Type) {
	tc.propagateExpected(expr, expected, false)
}

// propagateExpected is propagateExpectedType's body. viaNewtype records that the
// context arrived by stripping a newtype: below the newtype arm the walk carries the
// *base* (a leaf can only be narrowed to a primitive), but the true context is still
// the newtype — so the implicit-read-out check (lyra-E047) must not fire there, or
// `let c2: Cents = c` would report "cannot use Cents as i64" about an assignment
// whose two sides are one newtype. The flag rides the value-position chain (match/if
// arms, block tails, arithmetic operands: the same value in the same context) and
// resets through the aggregate arms, whose element recursions are genuinely new
// contexts.
func (tc *TypeChecker) propagateExpected(expr ast.Expression, expected types.Type, viaNewtype bool) {
	// A newtype context propagates its *base*: `type Percent = u8` is nominal
	// only, so `let p: Percent = 40 + 2` must narrow its leaves to u8 exactly as an
	// annotated u8 would. Without this the leaves stay untyped and the backend
	// lowers the arithmetic at the i64 default, then truncates on the way out —
	// `let s: Small = 200 + 100` would silently produce 44 where the same
	// expression against a bare u8 traps.
	// This is also where every newtype *constraint* is enforced, and it is here rather
	// than at the assignment sites because this is the one point a newtype context
	// reaches a value in *all* the positions it can arrive from — an annotation, an
	// argument, a return, an array element. Attached to the two assignment sites, as it
	// was until 08/12, `let p: Percent = 150` was checked and `show_it(150)` was not.
	if ct, ok := expected.(*types.ConstrainedType); ok {
		if from, ok := tc.typeTable.Get(expr); ok {
			tc.checkImplicitNewtypeConversion(expr, from, ct)
		}
		tc.checkNewtypeConstraints(expr, ct)
		tc.propagateExpected(expr, tc.resolveTypeIfKnown(ct.Type, expr.GetLocation()), true)
		// **Put the wrapper back on the root.** The recursion narrows the leaves against the
		// base, and the array arms re-record the node they were handed with the base's own
		// shape — so `let b: Bag = ["x"]` over `type Bag = []string` came out recorded as
		// `DynamicArray<string>`, and every later reference to `b` read that: returning it
		// was lyra-E046 ("cannot use DynamicArray<string> as Bag implicitly") and passing it
		// to a `(b: Bag)` parameter the same.
		//
		// A *scalar* base never showed it: its re-record is guarded by
		// `currentTypeIsUntyped`, false once checkVarDecl has recorded the annotation. The
		// array arms re-record unconditionally — deliberately, since a return body or an
		// argument has nothing else recording the node — so the two differed only in whether
		// anything overwrote the wrapper.
		//
		// The consumers that want the *shape* strip for themselves; inferIndexExpr above is
		// the one that had been relying on this overwrite to do it.
		tc.typeTable.Set(expr, ct)
		return
	}

	// Aggregate context: a tuple literal narrows element-wise against a tuple
	// context type, so `(20, 22)` against `(u8, u8)` pushes each declared element
	// width onto the matching literal leaf (recursing into a nested tuple). This
	// is the aggregate analogue of the scalar leaf cases below — concrete here is
	// a TupleType, not a primitive, so it's handled before the primitive check
	// that would otherwise reject it. Needed because an anonymous tuple literal's
	// elements are left untyped by inferTupleLiteralExpr precisely so a
	// surrounding annotation / data-ctor / struct field can narrow them here.
	// The same for an **anonymous struct literal**, matched by field *name* rather than
	// by position — the one difference from the tuple arm above, and the reason it is a
	// separate one.
	//
	// Its absence was not a narrowing inconvenience, it made the type unusable: an
	// anonymous struct literal's field types come from its own leaves, so `{ x: 1 }`
	// carried `{ x: untyped_int }` and `let a: { x: i64 } = { x: 1 }` reported
	// **"cannot assign struct to struct"** — a type refused against itself, with the
	// message naming the same thing twice. A *named* struct never hit it because
	// inferStructInstanceExpr narrows each field against the declaration; the anonymous
	// one has no declaration, so the annotation reaching it here is the only source of a
	// width. Fixed 08/08; hazard 8, in a list of aggregate forms with one missing.
	if asl, ok := expr.(*ast.AnonymousStructInstanceExpr); ok {
		ast_, ok := expected.(types.AnonymousStructType)
		if !ok {
			return
		}
		byName := make(map[string]types.Type, len(ast_.Fields))
		for _, f := range ast_.Fields {
			byName[f.Name] = f.Type
		}
		for i := range asl.Fields {
			f := &asl.Fields[i]
			want, found := byName[f.Name]
			if !found || f.Value == nil {
				continue
			}
			resolved := tc.resolveType(want, expr.GetLocation())
			tc.propagateExpectedType(f.Value, resolved)
			// Paired with the width push, for the reason the tuple and array arms give:
			// `{ m: None }` against `{ m: Maybe<i64> }` needs the instantiation too.
			tc.propagateInstantiation(f.Value, resolved)
			tc.checkLiteralRange("field "+f.Name, f.Value, resolved)
		}
		// Re-record with the context's field types, so the value the backend lowers has
		// the shape the annotation asked for rather than the one its leaves inferred.
		tc.typeTable.Set(expr, ast_)
		return
	}

	if tl, ok := expr.(*ast.TupleLiteralExpr); ok {
		tt, ok := expected.(types.TupleType)
		if !ok || len(tt.Elements) != len(tl.Elements) {
			// Not a tuple-shaped context — but the node may still be a construction the
			// context flavors: an *applied data constructor* (`Some(1)`) is this same
			// node kind, and its context is a ParameterizedType, so `shared Maybe<i64>`
			// lands its flavor here. (A genuine shape mismatch is assignability's to
			// report; the stamp on that path is inert.)
			tc.stampSharedConstruction(tl, expected)
			return
		}
		resolved := make([]types.Type, len(tt.Elements))
		for i, elem := range tl.Elements {
			resolved[i] = tc.resolveType(tt.Elements[i], elem.GetLocation())
			tc.propagateExpectedType(elem, resolved[i])
			// …and the element's generic *instantiation*, for the reason the array arms
			// below give: a construction solving none of its parameters stays the bare
			// declaration, so `let t: (Maybe<i64>, i64) = (None, 1)` left `None` recorded
			// as `Maybe` and the backend had no layout to lower it at.
			tc.propagateInstantiation(elem, resolved[i])
			// …and a leaf that does not fit the width it was just narrowed to is
			// reported here, because nothing downstream will. The scalar form has
			// checkLiteralRange at its assignment sites, but those look at the
			// declared type — which for `let t: (u8, u8) = (300, 1)` is a tuple, not
			// an integer, so the check returns immediately and the 300 sailed through
			// to a u8 slot.
			tc.checkLiteralRange(fmt.Sprintf("element %d", i+1), elem, resolved[i])
		}
		// Re-record the literal itself at the context's element widths, exactly as the
		// array case below does and for the same reason: narrowing the *leaves* is not
		// enough, because the backend builds the aggregate from the type recorded for
		// the tuple **node**. Left un-re-recorded, `f((10, 40))` against a `(u8, u8)`
		// parameter narrowed both leaves to u8 and still emitted
		// `call i8 @f({ i64, i64 })` into a `{ i8, i8 }` parameter — invalid IR, and a
		// miscompile that Apple clang cannot even diagnose (opaque pointers make the two
		// function types indistinguishable, and arm64 passes small structs in registers,
		// so the low bytes happen to carry the right values). Debian's typed-pointer
		// clang rejects it; found via ./asan.sh.
		//
		// Anonymous tuples only: those are the ones inferTupleLiteralExpr deliberately
		// leaves untyped for a context to fix. A *named* tuple is nominal and already
		// recorded against its declaration — possibly as a generic instantiation — so
		// overwriting it with the bare context type would lose that.
		if types.IsAnonymousTupleName(tl.Name) {
			tc.typeTable.Set(tl, types.TupleType{Name: tt.Name, Elements: resolved})
		}
		// The construction's own flavor, after the re-record above — which is
		// flavorless, so the order within this arm is what used to be a cross-walk
		// ordering rule repeated at every context site.
		tc.stampSharedConstruction(tl, expected)
		return
	}

	// Aggregate context: an array literal narrows each element against the context
	// array's element type (`[20, 22]` against `[2]u8` → each leaf u8). Like the
	// tuple case, this is needed because inferArrayLiteralType leaves the elements
	// untyped so a surrounding annotation / return type can fix their width. It also
	// re-records the literal with the concrete element type: an annotated `let` sets
	// the array node's type itself (checkVarDecl), but a function return only calls
	// this — without the re-record the array would lower at its inferred i64 element
	// width and mismatch a narrower return type (`() -> [3]u8 => [4, 5, 6]`).
	// The repeat form narrows the same way, through its single value. Written as its
	// own arm rather than folded into the one below because there is one leaf, not a
	// list, and the re-record is the same either way.
	if ar, ok := expr.(*ast.ArrayRepeatExpr); ok {
		// The context narrows the element and never the flavor, which the spelling fixed:
		// a context of the other flavor is lyra-E079's to report, so it pushes nothing.
		ctxElem := arrayContextElement(ar.Fixed, expected)
		if ctxElem != nil {
			resolved := tc.resolveType(ctxElem, expr.GetLocation())
			// The element recursion carries the element's own flavor with it:
			// `[]shared T` is an ordinary dynamic array whose *slots* hold boxes, and
			// resolved here is `shared T`, so the value's construction is stamped by
			// the same recursion that narrows it — the element case needs no side
			// channel through the recorded type, and it reaches a value built inside
			// a `match`/`if` arm, which the separate flavor walk never did.
			tc.propagateExpectedType(ar.Value, resolved)
			// …and the element's generic *instantiation*, which the width recursion
			// above does not carry. A construction that solves only some of its
			// parameters stays the bare declaration by design, so `[None; 8]` against
			// `[]Maybe<i64>` leaves `None` recorded as `Maybe` and the backend has no
			// layout to lower — the same `unknown named type "Maybe"` the return and
			// annotated-`let` positions had before propagateInstantiation existed.
			// Every other site that pushes a context into a construction pairs these
			// two calls; the array arms were the pair that had only one.
			tc.propagateInstantiation(ar.Value, resolved)
			tc.checkLiteralRange("repeated element", ar.Value, resolved)
			// Re-recorded at the narrowed element, in the repeat's own flavor. The backend
			// recovers a fixed repeat's count by folding `ar.Count` with the same helper.
			if !ar.Fixed {
				tc.typeTable.Set(expr, types.DynamicArrayType{ElementType: resolved})
			} else if size, ok := tc.repeatCountInConstParams(ar.Count); ok {
				tc.typeTable.Set(expr, types.StaticArrayType{ElementType: resolved, SizeVar: size})
			} else if n, ok := tc.arrayRepeatCount(ar); ok {
				tc.typeTable.Set(expr, types.StaticArrayType{ElementType: resolved, Size: n})
			}
		}
		// The array's own flavor (`shared [3]i64 = [7; 3]`), after the re-record above.
		tc.stampSharedConstruction(ar, expected)
		return
	}

	if al, ok := expr.(*ast.ArrayLiteralExpr); ok {
		ctxElem := arrayContextElement(al.Fixed, expected)
		if ctxElem == nil {
			tc.stampSharedConstruction(al, expected)
			return
		}
		resolved := tc.resolveType(ctxElem, expr.GetLocation())
		for i, elem := range al.Elements {
			// **A spread's operand is an array of the same elements**, so it takes the
			// context as an array, in its own flavor — pushing the element type into the
			// spread reached nothing, and `let b: []u8 = [...[0x55, 0x55], ...]` copied the
			// inner literal's i64 elements a byte at a time: 85, 0, 51, 0 (10/14, Vega's NES
			// tile check). A spread of a binding is its declared type's and narrows nothing.
			if sp, isSpread := elem.(*ast.SpreadExpr); isSpread {
				operand := types.Type(types.DynamicArrayType{ElementType: resolved})
				if t, ok := tc.typeTable.Get(sp.Value); ok {
					if st, fixed := t.(types.StaticArrayType); fixed {
						operand = types.StaticArrayType{ElementType: resolved, Size: st.Size}
					}
				}
				tc.propagateExpectedType(sp.Value, operand)
				continue
			}
			// As in the repeat arm: resolved carries the element's own flavor, so a
			// `[]shared T` context stamps each element's construction through the
			// same recursion that narrows its width.
			tc.propagateExpectedType(elem, resolved)
			// The instantiation half, for the reason the repeat arm above gives.
			tc.propagateInstantiation(elem, resolved)
			tc.checkLiteralRange(fmt.Sprintf("element %d", i+1), elem, resolved)
		}
		// Re-record at the concrete element type, in the literal's own flavor, so the backend
		// builds the right shape. It matters where nothing else records the type onto the
		// literal node — a return body (`() -> []i64 => [1, 2, 3]`) or an argument position —
		// since only an annotated `let` sets it via checkVarDecl.
		if al.Fixed {
			tc.typeTable.Set(al, types.StaticArrayType{ElementType: resolved, Size: len(al.Elements)})
		} else {
			tc.typeTable.Set(al, types.DynamicArrayType{ElementType: resolved})
		}
		// The array's own flavor (`shared [3]T`), after the flavorless re-record above.
		tc.stampSharedConstruction(al, expected)
		return
	}

	// A comprehension is a dynamic array of its result's values, so the context's element
	// narrows the result as it narrows a literal's elements — the literal arm's sibling
	// (rule 8). Without it `[i in 0..<3 | []]` against `[][]i64` left each `[]` with no
	// element type, which reached the backend as "dynamic array has no element type"
	// (10/01, Vega's tile_shapes).
	if ac, ok := expr.(*ast.ArrayCompExpr); ok {
		ctxElem := arrayContextElement(false, expected)
		if ctxElem == nil {
			tc.stampSharedConstruction(ac, expected)
			return
		}
		resolved := tc.resolveType(ctxElem, expr.GetLocation())
		tc.propagateExpectedType(ac.Result, resolved)
		tc.propagateInstantiation(ac.Result, resolved)
		tc.checkLiteralRange("each element", ac.Result, resolved)
		tc.typeTable.Set(ac, types.DynamicArrayType{ElementType: resolved})
		tc.stampSharedConstruction(ac, expected)
		return
	}

	// A construction leaf the width recursion has nothing to push into — a named
	// construction narrows its fields against its own declaration
	// (inferStructInstanceExpr) — so only the context's flavor lands here. Falls
	// through rather than returning: under a primitive context these nodes were and
	// remain terminal (the default arm below), and a primitive context's AllocationOf
	// is Unspecified, so the stamp is a no-op there.
	switch expr.(type) {
	case *ast.DataConstructorExpr, *ast.StructInstanceExpr:
		tc.stampSharedConstruction(expr, expected)
	}

	// A match/if/block is a value made of its arm/branch/tail bodies, so the context
	// pushes through to each of them — *whatever* kind the context is. These arms sat
	// under the primitive guard below until 08/27, so an aggregate context stopped at
	// the node instead of reaching the construction inside the arm: the width half
	// left an arm's tuple or array literal at its untyped default (the invalid-IR
	// class the aggregate arms' re-records exist for), and the flavor half was the
	// reason the old allocation walk carried its own copy of exactly this recursion.
	switch e := expr.(type) {
	case *ast.MatchExpr:
		for _, arm := range e.MatchArms {
			tc.propagateExpected(arm.Body, expected, viaNewtype)
		}
		tc.recordUntypedValueNode(e, expected)
		// **And the node itself takes the flavor its arms just took.** The arms build
		// `shared` values, so the match *is* one, and until 09/23 its recorded type did
		// not say so — harmless while nothing read it, and a false report the moment an
		// argument check asked what flavor it was being handed.
		tc.stampSharedConstruction(e, expected)
		return
	case *ast.IfExpr:
		if e.Then != nil {
			tc.propagateExpected(e.Then, expected, viaNewtype)
		}
		if e.Else != nil {
			tc.propagateExpected(e.Else, expected, viaNewtype)
		}
		tc.recordUntypedValueNode(e, expected)
		tc.stampSharedConstruction(e, expected)
		return
	case *ast.BlockExpr:
		// A block's value is its last statement, when that's an expression.
		if n := len(e.Statements); n > 0 {
			if es, ok := e.Statements[n-1].(*ast.ExpressionStmt); ok {
				tc.propagateExpected(es.Expression, expected, viaNewtype)
			}
		}
		tc.recordUntypedValueNode(e, expected)
		return
	case *ast.UnsafeBlockExpr:
		// An `unsafe { … }` block's value is its body's, so the context reaches it as it
		// reaches a plain block's. Missing until 09/30: `let p: ^u8 = unsafe { nullptr }`
		// was lyra-E069, though the annotation is right there — found by `pointer_at`,
		// whose every use is inside one.
		if e.Body != nil {
			tc.propagateExpected(e.Body, expected, viaNewtype)
		}
		tc.recordUntypedValueNode(e, expected)
		return
	}

	// `nullptr` is a leaf whose context is a *pointer*, so it cannot wait for the
	// primitive guard below — this is the only place a pointee ever reaches it. The
	// recorded type is what the backend emits the constant at: raw pointers are
	// typed in the IR clang 15 still consumes, so `^u8 null` and `^i64 null` are
	// different constants and an unrecorded one has no width to choose.
	//
	// Unconditional, unlike the numeric leaves' `currentTypeIsUntyped` guard: there
	// is no widening ladder here to protect a narrower earlier decision, and every
	// context that reaches a given literal is the same pointer type — a second one
	// that disagreed is a type error the assignability check has already reported.
	// `pointer_at(address)` is the same leaf with an address (pointer_at.go).
	if _, isNull := expr.(*ast.NullPtrExpr); isNull || tc.isUntypedPointerCall(expr) {
		if pt, ok := expected.(types.RawPointerType); ok {
			tc.typeTable.Set(expr, pt)
		}
		return
	}

	cp, ok := expected.(types.PrimitiveType)
	if !ok {
		// A non-primitive context reaches no leaf arm below, but a settled value in it
		// is still the read-out surface: `take(b)` against `(xs: []string)` for a
		// `type Bag = []string` is the same silent discard as `take(c)` against
		// `(x: i64)`, and lyra-E047 is position-uniform now that `base(...)` gives
		// every base a spelling (08/28). Guarded exactly as the default arm below is.
		if !viaNewtype {
			if from, ok := tc.typeTable.Get(expr); ok {
				tc.checkImplicitNewtypeReadout(expr, from, expected)
			}
		}
		return
	}
	switch e := expr.(type) {
	case *ast.IntegerLiteralExpr:
		if _, fixed := types.FixedFormatOf(cp.Name); fixed {
			// Recorded whether it fits or not, as a negated minimum's magnitude doesn't:
			// checkLiteralRange reports the one that doesn't, and the backend refuses
			// any that got past it.
			if tc.currentTypeIsUntyped(e) {
				tc.typeTable.Set(e, cp)
			}
			return
		}
		if isAnyConcreteFloat(cp.Name) {
			// An int literal adapting to a float context (`let x: f64 = 5`, a call
			// argument against a float param, a float field/payload/return).
			// Assignability admits it, but only this re-record makes the backend
			// lower a float constant — an untyped leaf falls back to i64, putting
			// an integer value in a float slot (garbage print output, invalid IR
			// the moment it meets a real float in arithmetic).
			if tc.currentTypeIsUntyped(e) {
				tc.typeTable.Set(e, cp)
			}
			return
		}
		if !isAnyConcreteInt(cp.Name) {
			return
		}
		if !tc.currentTypeIsUntyped(e) {
			return
		}
		// Only narrow when the literal actually fits the context width. A value
		// that doesn't (`i8(x) < 300`) is left untyped rather than silently wrapped
		// to the narrow type; it then surfaces loudly downstream (a fold-based
		// overflow error at a decl/reassign site, or a width mismatch in the
		// backend) instead of miscompiling. This also keeps propagation from
		// double-reporting the overflow that checkLiteralRange already owns.
		// A **wide** literal narrows only to a 128-bit type — the only widths that can
		// hold it — and recording that is what makes the backend emit the constant at
		// i128/u128 rather than at the i64 default. A narrower context is left alone
		// here and reported by checkLiteralRange, which owns the message.
		if e.IsWide() {
			if cp.Name == types.Int128 || cp.Name == types.UInt128 {
				tc.typeTable.Set(e, cp)
			}
			return
		}
		if !integerFitsInType(e.Value, cp.Name) {
			return
		}
		tc.typeTable.Set(e, cp)
	case *ast.FloatLiteralExpr:
		if _, fixed := types.FixedFormatOf(cp.Name); fixed {
			if tc.currentTypeIsUntyped(e) {
				tc.typeTable.Set(e, cp)
			}
			return
		}
		if !isAnyConcreteFloat(cp.Name) || !tc.currentTypeIsUntyped(e) {
			return
		}
		tc.typeTable.Set(e, cp)
	case *ast.MathBinaryOpExpr:
		tc.propagateExpected(e.Left, expected, viaNewtype)
		// A shift is width-preserving on the *left* only: its right operand is a
		// count with its own type, so pushing the shifted value's width onto it
		// would narrow an unrelated leaf (and, for a small signed target, fail the
		// fits-check and leave it untyped for no reason).
		if !e.Operator.IsShift() {
			tc.propagateExpected(e.Right, expected, viaNewtype)
		}
	case *ast.BitwiseNotExpr:
		tc.propagateExpected(e.Operand, expected, viaNewtype)
	case *ast.NegationExpr:
		// A negated integer literal whose *negation* is exactly the signed
		// target's minimum (i8 -128, i16 -32768, i32 -2147483648) must narrow to
		// that target — the narrow-width analogue of the i64-min literal handled
		// in inferNegationExpr. Its positive magnitude (2^(bits-1)) doesn't fit
		// the type as a positive value, so the generic recursion below would fail
		// the fits-check and leave the operand untyped (→ i64), lowering an i64
		// value into a narrow slot and emitting invalid IR the moment it meets a
		// proper-width operand in arithmetic. Narrow the operand leaf directly:
		// the backend's `sub 0, 2^(bits-1)` yields the min bit pattern at that
		// width, and checkLiteralRange has already accepted the value.
		if lit, ok := e.Operand.(*ast.IntegerLiteralExpr); ok && !lit.Unsigned && !lit.IsWide() && tc.currentTypeIsUntyped(lit) {
			if mag, isMin := signedTypeMinMagnitude(cp.Name); isMin && lit.Value == mag {
				tc.typeTable.Set(lit, cp)
				return
			}
		}
		tc.propagateExpected(e.Operand, expected, viaNewtype)
	default:
		// A terminal node — one the walk does not descend into: an identifier, a
		// call, a member or index read. This is where a newtype meets a base-typed
		// context as a settled value rather than as a narrowable literal, so it is
		// where the implicit read-out is refused (lyra-E047) — unless the base
		// context was derived by the newtype arm above, in which case the true
		// context is the newtype itself and nothing is being read out.
		if !viaNewtype {
			if from, ok := tc.typeTable.Get(expr); ok {
				tc.checkImplicitNewtypeReadout(expr, from, expected)
			}
		}
	}
}

// stampSharedConstruction stamps a construction node's recorded type with the
// context's `shared` flavor, so the backend heap-boxes it (and the ownership pass
// sees it as a managed / reuse-eligible value). Allocation is a use-site flavor, so
// only a construction — whose flavor is context-determined — is ever passed here; an
// identifier or call already carries its own definite flavor and the walk leaves it
// alone. Stamping via WithAllocation is safe: assignability/allocation-compat already
// passed against the context type, and a context whose AllocationOf is not Shared
// changes nothing.
func (tc *TypeChecker) stampSharedConstruction(expr ast.Expression, expected types.Type) {
	if types.AllocationOf(expected) != types.Shared {
		return
	}
	if t, ok := tc.typeTable.Get(expr); ok {
		tc.typeTable.Set(expr, types.WithAllocation(t, types.Shared))
	}
}

// recordUntypedValueNode gives a match/if/block node itself the context's width when
// its arms left it untyped (all of them were untyped literals). Meaningful only for a
// primitive context: an aggregate context has nothing to record here, since the
// aggregate arms re-record their own nodes.
func (tc *TypeChecker) recordUntypedValueNode(expr ast.Expression, expected types.Type) {
	if cp, ok := expected.(types.PrimitiveType); ok && tc.currentTypeIsUntyped(expr) {
		tc.typeTable.Set(expr, cp)
	}
}

// currentTypeIsUntyped reports whether expr's currently recorded type is an
// untyped literal type (so propagateExpectedType may overwrite it with a concrete
// width). A leaf that already has a concrete type is left alone.
// payloadIsAGuess reports whether a construction's payload got its type from this
// expression's own defaults rather than from a decision the program made — so that a
// context naming a different type may still override it (markDefaultedConstruction).
//
// Three kinds of guess, and the last two were missing until 09/13:
//
//   - an **untyped literal** leaf, or a payload that is itself a defaulted construction:
//     `Some 7` is a `Maybe<i64>` only because 7 defaults to i64;
//   - an **array literal or repeat whose elements are unsettled** (`[]`, `[1]`): `Some([1])`
//     is `Maybe<[]i64>` only because 1 defaults to i64. (Until 09/14 the literal's *flavor*
//     was the guess, fixed by default and widened by context; the spelling decides it now);
//   - an **anonymous tuple literal holding a guess**, which is how `Some((1, 2))` against
//     `Maybe<(u8, u8)>` and `Some(([1], 2))` against `Maybe<([]i64, i64)>` reach one.
//
// A named tuple is nominal and a binding has a type of its own, so neither is a guess.
func (tc *TypeChecker) payloadIsAGuess(elem ast.Expression) bool {
	if tc.currentTypeIsUntyped(elem) || tc.defaultedCtors[elem] {
		return true
	}
	switch e := elem.(type) {
	case *ast.ArrayLiteralExpr, *ast.ArrayRepeatExpr:
		// Its element type, not its flavor: `Some([1])` is a `Maybe<[]i64>` only because 1
		// defaults to i64, so `Maybe<[]u8>` may still override it. The flavor was spelled.
		t, _ := tc.typeTable.Get(elem)
		return isUnsettledArrayLiteral(elem, t)
	case *ast.TupleLiteralExpr:
		if !types.IsAnonymousTupleName(e.Name) {
			return false
		}
		for _, el := range e.Elements {
			if tc.payloadIsAGuess(el) {
				return true
			}
		}
	case *ast.IfExpr:
		// **A branch is a guess when every arm's value is**: `Some(if b { [] } else { [1] })`
		// is a `Maybe<[]i64>` only because 1 defaults to i64, as `Some([1])` is, so
		// `Maybe<[]u8>` may still decide it (10/13). One arm the program settled settles the
		// join, and a context differing from it is assignability's to refuse.
		return e.Else != nil && tc.payloadIsAGuess(e.Then) && tc.payloadIsAGuess(e.Else)
	case *ast.MatchExpr:
		for _, arm := range e.MatchArms {
			if !tc.payloadIsAGuess(arm.Body) {
				return false
			}
		}
		return len(e.MatchArms) > 0
	case *ast.BlockExpr:
		if n := len(e.Statements); n > 0 {
			if es, ok := e.Statements[n-1].(*ast.ExpressionStmt); ok {
				return tc.payloadIsAGuess(es.Expression)
			}
		}
	}
	return false
}

func (tc *TypeChecker) currentTypeIsUntyped(expr ast.Expression) bool {
	t, ok := tc.typeTable.Get(expr)
	if !ok {
		return true // not yet recorded — safe to set
	}
	p, ok := t.(types.PrimitiveType)
	if !ok {
		return false
	}
	return p.Name == types.UntypedInt || p.Name == types.UntypedSignedInt || p.Name == types.UntypedFloat
}

func isLiteralZero(expr ast.Expression) bool {
	if e, ok := expr.(*ast.FloatLiteralExpr); ok {
		return e.Value == 0
	}
	// Fold compile-time integer constants so a constant zero divisor is caught
	// even when it isn't written as a bare 0 literal (e.g. 5 - 5, 2 * 0). A bare
	// 0 still folds through extractIntLiteralValue's IntegerLiteralExpr case.
	if value, ok := extractIntLiteralValue(expr); ok {
		return value == 0
	}
	return false
}

// inferArrayLiteralType infers the type of an array literal expression: `#[…]` is a
// `[N]T`, its length the element count, and `[…]` a `[]T`. **The spelling is the flavor**
// (09/14) — no context changes it, and neither converts to the other (lyra-E079). The
// element type is the common type of all elements (via branchCommonType), each inferred
// against the context's element type first; an empty literal's is nil, for the context to
// supply.
func (tc *TypeChecker) inferArrayLiteralType(expr *ast.ArrayLiteralExpr) types.Type {
	var elemType types.Type
	spread := false
	// **The context narrows as it descends, and reaches each element before the join.**
	// Each element is inferred against the element type the literal is wanted as, then
	// takes that type where it can (elementTakesContext) — so the join below compares
	// what the context will build rather than each element's own guess. Without it
	// `[[1], [2, 3]]` under `[][]i64` and `[Some([1]), Some([2, 3])]` under
	// `[]Maybe<[]i64>` were refused as elements "not compatible" with each other, before
	// the annotation that made them compatible was ever consulted (09/13).
	elemContext := tc.arrayElementContext(expr.GetLocation())
	contextFailed := false
	// **With no context, an element that fails waits for its siblings.** Elements are
	// inferred one by one, so in `column([box(1.0), sized(None, Some(2.0))])` the generic
	// `sized` had nothing to solve its `e` from but a sibling already typed `Node<Ev>`
	// (10/27). Such an element is set aside, its errors held back, and inferred again after
	// the others in the context the first settled sibling gives — or in none, reporting
	// as it did, when no sibling settles anything. An element that infers is inferred once.
	var deferred []ast.Expression
	for _, el := range expr.Elements {
		var t types.Type
		if sp, ok := el.(*ast.SpreadExpr); ok {
			// `...xs` contributes xs's *element* type, not xs's type, and makes the
			// result dynamic (see below).
			t = tc.inferSpreadElementType(sp)
			spread = true
			if t == nil {
				// A spread that did not type has already been reported, and unlike an
				// ordinary element it cannot be skipped: continuing would infer the
				// literal from its *other* elements and then fail assignability against
				// the annotation, reporting a second error about a type the author never
				// wrote. Give up on the literal instead.
				return nil
			}
		} else {
			restoreExpected := func() {}
			if elemContext != nil {
				restoreExpected = tc.pushExpectedType(elemContext, el.GetLocation())
			}
			errorCount := len(tc.errors)
			mark := tc.typeTable.Journal()
			t = tc.inferExprType(el) // keep untyped (UntypedInt, etc.) so the annotation can widen
			restoreExpected()
			if elemContext == nil && len(expr.Elements) > 1 && (t == nil || tc.addedErrorSince(errorCount)) {
				// Its errors held back, its types forgotten: inferred again below, it
				// reports what it finds then (TypeTable.Journal).
				tc.errors = tc.errors[:errorCount]
				tc.typeTable.EndJournal(mark, true)
				deferred = append(deferred, el)
				continue
			}
			tc.typeTable.EndJournal(mark, false)
			if t != nil && elemContext != nil {
				var reported bool
				t, reported = tc.elementTakesContext(el, t, elemContext)
				// The element's payload is wrong for the context, and has said so. Give up
				// on the literal, as a failed spread does: continuing would compare it
				// against its siblings or the annotation and report the same mistake again.
				if reported {
					contextFailed = true
				}
			}
		}
		if t == nil {
			continue
		}
		if elemType == nil {
			elemType = t
			continue
		}
		common, ok := branchCommonType(elemType, t)
		if !ok && contextFailed {
			continue // a sibling already failed its context; this would restate it
		}
		if !ok {
			tc.addError(el.GetLocation(), SeverityError,
				"array literal: element type %s is not compatible with preceding element type %s",
				t, elemType)
			return nil
		}
		elemType = common
	}
	for _, el := range deferred {
		restoreExpected := func() {}
		if elemType != nil && mentionsNoTypeVar(elemType) && !hasUntypedLeaf(elemType) {
			restoreExpected = tc.pushExpectedType(elemType, el.GetLocation())
		}
		t := tc.inferExprType(el)
		restoreExpected()
		if t == nil {
			continue
		}
		if elemType == nil {
			elemType = t
			continue
		}
		common, ok := branchCommonType(elemType, t)
		if !ok {
			tc.addError(el.GetLocation(), SeverityError,
				"array literal: element type %s is not compatible with preceding element type %s",
				t, elemType)
			return nil
		}
		elemType = common
	}
	if contextFailed {
		return nil
	}
	// An element that contributed a bare declaration takes the instantiation its
	// siblings solved — `[Some(1), None]` — the same push a match's arms get after
	// their join. A no-op when the element type is not an instantiation, and a spread
	// is not a construction to stamp.
	for _, el := range expr.Elements {
		if _, isSpread := el.(*ast.SpreadExpr); !isSpread {
			tc.pushSettledInstantiation(el, elemType)
			// …and an empty array element takes its siblings' element type: in `[["a"], []]`
			// the join is `[]string`, and the `[]` recorded with no element type has nothing
			// to lower as until it is told. Before 09/14 the two were fixed arrays of
			// different lengths and never joined, so no element was ever left empty here.
			if t, ok := tc.typeTable.Get(el); ok && arrayHasNoElementType(t) {
				tc.propagateExpectedType(el, elemType)
			}
		}
	}
	if !expr.Fixed {
		return types.DynamicArrayType{ElementType: elemType}
	}
	if spread {
		// **A spread builds a `[]T`, never a `[N]T`** — even when every operand happens to
		// be fixed and the lengths would add up. A `[N]T` carries its size in its type, so
		// deciding it from the operands' types would make `#[...xs, 1]` change type when
		// `xs`'s *declaration* changes from `[3]i64` to `[]i64`.
		tc.addErrorCode(expr.GetLocation(), SeverityError, diag.CodeFixedArraySpread,
			"a fixed array literal cannot spread: its length is part of its type — write `[...]` to splice into a dynamic array")
		return nil
	}
	return types.StaticArrayType{ElementType: elemType, Size: len(expr.Elements)}
}

// arrayHasNoElementType reports whether t is an array whose element type is unknown — the
// empty literal before anything has said what it holds.
func arrayHasNoElementType(t types.Type) bool {
	switch a := t.(type) {
	case types.DynamicArrayType:
		return a.ElementType == nil
	case types.StaticArrayType:
		return a.ElementType == nil
	}
	return false
}

// arrayContextElement is the element type an array context offers a literal or repeat of
// the given spelling: a `[N]T` context's to a `#[…]`, a `[]T` context's to a `[…]`, and
// nothing across flavors — the spelling is the flavor, and the mismatch is lyra-E079's.
func arrayContextElement(fixed bool, expected types.Type) types.Type {
	switch at := expected.(type) {
	case types.StaticArrayType:
		if fixed {
			return at.ElementType
		}
	case types.DynamicArrayType:
		if !fixed {
			return at.ElementType
		}
	}
	return nil
}

// arrayElementContext is the element type the innermost context wants an array literal's
// elements to have, or nil where there is no array context or it still mentions a variable.
func (tc *TypeChecker) arrayElementContext(loc ast.Location) types.Type {
	want := tc.currentExpectedType()
	if want == nil {
		return nil
	}
	var elem types.Type
	switch a := tc.stripNewtypeResolving(want, loc).(type) {
	case types.DynamicArrayType:
		elem = a.ElementType
	case types.StaticArrayType:
		elem = a.ElementType
	default:
		return nil
	}
	if elem == nil || !mentionsNoTypeVar(elem) {
		return nil
	}
	return tc.resolveTypeIfKnown(elem, loc)
}

// tupleElementContexts is arrayElementContext for an anonymous tuple literal of n
// elements: the type the innermost context wants each element to have, nil for one that
// still mentions a variable, and nil altogether where the context is no tuple of n.
func (tc *TypeChecker) tupleElementContexts(n int, loc ast.Location) []types.Type {
	want := tc.currentExpectedType()
	if want == nil {
		return nil
	}
	tt, ok := tc.stripNewtypeResolving(want, loc).(types.TupleType)
	if !ok || len(tt.Elements) != n {
		return nil
	}
	out := make([]types.Type, n)
	for i, elem := range tt.Elements {
		if elem != nil && mentionsNoTypeVar(elem) {
			out[i] = tc.resolveTypeIfKnown(elem, loc)
		}
	}
	return out
}

// elementTakesContext applies an array literal's element context to one element before
// the elements are joined, and answers the element's type afterwards.
//
// Two ways an element takes it, and neither widens anything that is not a literal:
//
//   - **a literal that can be built as the element type** (assignableValue — so an array
//     literal becomes the `[]T` its context asks for, a tuple literal takes its widths)
//     is narrowed and re-recorded, which is what lets `[1]` and `[2, 3]` join as two
//     `[]i64`s. A fixed-array *binding* is not assignable to `[]T` and is left alone;
//   - **an open construction** (`Some([1])`, `None`) is stamped with the instantiation.
//
// **Their diagnostics are kept**, and that is load-bearing rather than tidy: narrowing
// is where a literal meets the width it must fit, and once `[Some([300])]` has been
// narrowed to `u8` no later check can see the overflow — discarding it here compiled the
// program. reported says a construction's payload was refused for the context, which the
// caller treats as the literal having failed, so the site that pushed the context does
// not refuse it a second time. An element that simply cannot take the context keeps its
// own type, and a genuine disagreement between elements is still the join's error.
func (tc *TypeChecker) elementTakesContext(el ast.Expression, t, want types.Type) (types.Type, bool) {
	if tc.contextRefused[el] {
		return t, true
	}
	// **Only an element whose shape the context can change.** A scalar leaf is narrowed
	// later, by the site that pushed the context; narrowing it here as well restated
	// `[1, 2]`'s leaves as `i64` in a size mismatch against `[3]i64`, where the message
	// had said `integer literal` — which is what those diagnostics are about.
	switch el.(type) {
	case *ast.ArrayLiteralExpr, *ast.ArrayRepeatExpr, *ast.TupleLiteralExpr, *ast.DataConstructorExpr:
	default:
		return t, false
	}
	// A nested literal spelled for the other flavor — `#[[1, 2], [3, 4]]` for a `[2][2]u8` —
	// names its fix here, as a top-level one does in contextualType; the outer literal's
	// mismatch would otherwise report only the two whole types.
	if tc.reportArrayLiteralFlavor(el, want) {
		if tc.contextRefused == nil {
			tc.contextRefused = map[ast.Expression]bool{}
		}
		tc.contextRefused[el] = true
		return t, true
	}
	if tc.assignableValue(el, t, want) {
		tc.propagateExpectedType(el, want)
	}
	if reported := tc.propagateInstantiation(el, want); reported {
		if tc.contextRefused == nil {
			tc.contextRefused = map[ast.Expression]bool{}
		}
		tc.contextRefused[el] = true
		return t, true
	}
	if recorded, ok := tc.typeTable.Get(el); ok && recorded != nil {
		return recorded, false
	}
	return t, false
}

// inferSpreadElementType types `...xs` in element position: the operand must be an array,
// and what it contributes is that array's element type.
//
// A string is refused by name rather than by shape. It is the one other thing a reader
// might expect to splice, and `to_runes()` is the spelling that does it — the same
// refuse-and-name-the-fix the `split` trap and the `++` conversion hint follow.
func (tc *TypeChecker) inferSpreadElementType(sp *ast.SpreadExpr) types.Type {
	operand := tc.inferExprType(sp.Value)
	if operand == nil {
		return nil
	}
	switch a := tc.stripNewtypeResolving(operand, sp.GetLocation()).(type) {
	case types.DynamicArrayType:
		return a.ElementType
	case types.StaticArrayType:
		return a.ElementType
	}
	hint := ""
	if types.IsString(tc.stripNewtypeResolving(operand, sp.GetLocation())) {
		hint = " — spread an array; `to_runes()` turns a string into one"
	}
	tc.addError(sp.GetLocation(), SeverityError,
		"a spread `...` needs an array, got %s%s", operand, hint)
	return nil
}

func (tc *TypeChecker) inferStringConcatExpr(expr *ast.StringConcatExpr) types.Type {
	left := tc.inferExprType(expr.Left)
	right := tc.inferExprType(expr.Right)

	if left == nil || right == nil {
		return nil
	}

	if !types.IsString(left) || !types.IsString(right) {
		tc.addError(expr.GetLocation(), SeverityError,
			"operator ++: operands must be strings, got %s and %s%s",
			left, right, concatFixHint(left, right))
		return nil
	}

	return types.PrimitiveType{Name: types.String}
}

// concatFixHint names the spelling that turns a non-string operand into one.
//
// **`++` deliberately does not convert**, and this is what that decision costs an author
// unless the message pays it back. Accepting `string ++ rune` would be an implicit
// conversion in a language that refuses them everywhere else — `let c: Cents = plain_i64`
// is refused (lyra-E046), `i64(x)` on a float is refused, and `string(r)` on a rune is
// refused *by name*, saying that conversion "only reads a value of that type back out". An
// operator quietly performing the conversion its own conversion function declines would be
// two mechanisms disagreeing, and the slope has a known bottom: if a rune converts, so does
// an integer, and `++` becomes JavaScript's `+` — which is the thing having a separate
// concatenation operator buys avoiding.
//
// So the answer is refuse-and-name-the-fix, the pattern lyra-E046, lyra-E043 and the
// float→int rejection all follow. `show` rather than a new `to_string`: it is already the
// language's stringification, ships for every printable scalar, and a second name for one
// mechanism is the redundancy this project keeps deleting. What it is *not* is guessable
// from a rune, which is exactly why it belongs in the message.
func concatFixHint(left, right types.Type) string {
	side := ""
	switch {
	case !types.IsString(left) && !types.IsString(right):
		side = "each operand"
	case !types.IsString(left):
		side = "the left operand"
	default:
		side = "the right operand"
	}
	return fmt.Sprintf(" — `++` does not convert; render %s first, with `.show()` or `\"${…}\"` interpolation", side)
}

// inferInterpolatedStringExpr type-checks a `"… ${expr} …"`. Each segment is
// either a literal text chunk (already a `string`) or an interpolated
// expression, which must be a **printable** scalar — exactly the set
// `print`/`println` accept (string, any integer/float, bool, rune) — because the
// backend formats it to text with the same `formatForPrint` machinery. An
// untyped numeric-literal segment is settled to its default width (mirroring
// `inferPrintCall`) so the backend reads a concrete type off it. The whole
// expression is always a `string`.
func (tc *TypeChecker) inferInterpolatedStringExpr(e *ast.InterpolatedStringExpr) types.Type {
	str := types.PrimitiveType{Name: types.String}
	for i, seg := range e.Segments {
		segType := tc.inferExprType(seg)
		if segType == nil {
			continue // a failure already reported in the segment; check the rest
		}
		// A type parameter bound by a `show` trait is rewritten to `seg.show()` — see
		// typechecker_show.go. The segment then *is* a string, so the printable check
		// below is unchanged and the backend sees an ordinary bound-dispatched call.
		if rewritten, rewrittenType, ok := tc.desugarShowOperand(seg, segType); ok {
			e.Segments[i] = rewritten
			seg, segType = rewritten, rewrittenType
			if segType == nil {
				continue
			}
		}
		if !isPrintableType(segType) {
			if g, isVar := segType.(types.GenericType); isVar {
				tc.reportUnshowableTypeParameter(seg, g, "interpolate")
				continue
			}
			if tc.inShowImplFor(segType) {
				tc.reportShowSelfRecursion(seg, segType, "interpolate")
				continue
			}
			tc.addError(seg.GetLocation(), SeverityError,
				"cannot interpolate a value of type %s (expected a string, an integer, a float, bool, or rune)",
				segType)
			continue
		}
		if types.IsNumeric(segType) {
			tc.propagateExpectedType(seg, promoteToDefault(segType))
		}
	}
	return str
}

// isIntegerOperand reports whether t is acceptable where a bitwise or shift
// operator wants an integer: any concrete width, or an untyped integer literal
// still awaiting its context. Deliberately excludes every float, including
// untyped_float — `IsNumeric` is the wrong test for these operators.
func isIntegerOperand(t types.Type) bool {
	// A constrained newtype over an integer is one: `type Mask = u8` is a u8
	// wearing a name, and masking it is exactly what such a type is for.
	p, ok := types.StripNewtype(t).(types.PrimitiveType)
	if !ok {
		return false
	}
	return isAnyConcreteInt(p.Name) ||
		p.Name == types.UntypedInt || p.Name == types.UntypedSignedInt
}

// inferBitwiseNotExpr types `~x`, the bitwise complement. Integers only, and the
// result is the operand's own type — complementing does not change width, and
// unlike negation it is meaningful on unsigned types (`~u8(0)` is 255).
func (tc *TypeChecker) inferBitwiseNotExpr(expr *ast.BitwiseNotExpr) types.Type {
	operandType := tc.inferExprType(expr.Operand)
	if operandType == nil {
		return nil
	}
	if result, handled := tc.dispatchUnaryOperator(expr, "~", operandType); handled {
		return result
	}
	if !isIntegerOperand(operandType) {
		tc.addError(expr.GetLocation(), SeverityError,
			"operator ~: operand must be an integer, got %s", operandType)
		return nil
	}
	tc.typeTable.Set(expr, operandType)
	return operandType
}

func (tc *TypeChecker) inferNegationExpr(expr *ast.NegationExpr) types.Type {
	// -9223372036854775808 is the minimum i64. Its magnitude (2^63) overflows
	// int64 as a *positive* literal, so the collector records it as an Unsigned
	// (u64) literal — but negated it is exactly i64 min, a valid signed value.
	// Recognize it before the generic "cannot negate unsigned" rejection below.
	// The literal's bit pattern already equals i64 min and `0 - i64min == i64min`
	// in two's complement, so the backend's `sub 0, x` emits the right bits; a
	// narrower signed target is still caught by checkLiteralRange.
	if lit, ok := expr.Operand.(*ast.IntegerLiteralExpr); ok && lit.Unsigned {
		if lit.UnsignedValue() == uint64(1)<<63 {
			return types.PrimitiveType{Name: types.UntypedSignedInt}
		}
		tc.addError(expr.GetLocation(), SeverityError,
			"negated literal -%d is out of range for a signed integer (below the minimum i64, -9223372036854775808)",
			lit.UnsignedValue())
		return nil
	}

	operandType := tc.inferExprType(expr.Operand)
	if operandType == nil {
		return nil
	}
	// A user type may define prefix `-` as `(-_)`. Kind, not spelling, tells it from
	// binary `-`: a type may implement either without the other.
	if result, handled := tc.dispatchUnaryOperator(expr, "-", operandType); handled {
		return result
	}
	if !types.IsNumeric(operandType) {
		tc.addError(expr.GetLocation(), SeverityError,
			"cannot negate non-numeric type %s", operandType)
		return nil
	}
	p, ok := operandType.(types.PrimitiveType)
	if ok && isAnyConcreteUnsignedInt(p.Name) {
		tc.addError(expr.GetLocation(), SeverityError,
			"cannot negate unsigned type %s", operandType)
		return nil
	}
	if ok && (p.Name == types.UntypedInt || p.Name == types.UntypedSignedInt) {
		return types.PrimitiveType{Name: types.UntypedSignedInt}
	}
	return operandType
}

// applyConstructorTurbofish binds a construction's explicit type arguments into subst,
// reporting a wrong count, and answers whether there were any.
func (tc *TypeChecker) applyConstructorTurbofish(expr *ast.TupleLiteralExpr, decl *ast.TypeDeclStmt, subst map[string]types.Type) bool {
	if len(expr.GenericArguments) == 0 || decl == nil {
		return false
	}
	if len(expr.GenericArguments) != len(decl.GenericParams) {
		tc.addError(expr.GetLocation(), SeverityError,
			"%s::<…> takes %d type argument(s), one per parameter of %s, but was given %d",
			expr.Name, len(decl.GenericParams), decl.Name, len(expr.GenericArguments))
		if tc.badTurbofish == nil {
			tc.badTurbofish = map[ast.Expression]bool{}
		}
		tc.badTurbofish[expr] = true
		return false
	}
	for i, p := range decl.GenericParams {
		if t := tc.resolveType(expr.GenericArguments[i], expr.GetLocation()); t != nil {
			subst[p.Name] = t
		}
	}
	return true
}

// checkConstructorArity reports a constructor applied to the wrong number of values, and
// answers the name of the type variable an empty application makes void ("" if none).
//
// **Applied to nothing is how a `void` payload is written**: `Ok()` builds a
// `Result<void, e>`, which has no value to put in the parentheses (Lyra has no unit
// value). It is allowed exactly when the constructor has one field and that field is
// `void` — which FieldTypes already reports as no field at all — or a type variable, which
// the empty application then binds to `void`. A nullary constructor is written bare
// (`None`), not `None()`.
//
// Otherwise the count must match the flat fields (`Rect(3, 4)`). **Unchecked until
// 09/28**: `Some(1, 2)` against a `Maybe<i64>` and `Two(1)` against `Two(i64, i64)`
// type-checked, the extra value ignored and the missing one never built.
func (tc *TypeChecker) checkConstructorArity(expr *ast.TupleLiteralExpr, name string, ctor types.DataTypeConstructor) string {
	fields := ctor.FieldTypes()
	given := len(expr.Elements)
	if len(ctor.Params) == 0 {
		if given == 0 {
			tc.addError(expr.GetLocation(), SeverityError,
				"%s takes no payload; write it bare, as `%s`", name, name)
		} else {
			tc.addError(expr.GetLocation(), SeverityError,
				"%s takes no payload but was given %d value(s)", name, given)
		}
		return ""
	}
	if len(fields) == 0 {
		// A declared `void` payload (`Done(void)`): only the empty application builds it.
		if given != 0 {
			tc.addError(expr.GetLocation(), SeverityError,
				"%s's payload is void, so it is written `%s()`", name, name)
		}
		return ""
	}
	if given == 0 {
		if v, isVar := fields[0].(types.GenericType); isVar && len(fields) == 1 {
			return v.Name
		}
		tc.addError(expr.GetLocation(), SeverityError,
			"%s takes %d argument(s); `%s()` is only for a void payload", name, len(fields), name)
		return ""
	}
	if given == len(fields) {
		return ""
	}
	tc.addError(expr.GetLocation(), SeverityError,
		"%s takes %d argument(s) but was given %d", name, len(fields), given)
	return ""
}

// warnSpacedMinus reports a constructor juxtaposed with a `-` spaced on both sides, `Some - 1`
// (lyra-W033): it reads as a subtraction and is `Some(-1)`, which compiles. Asked where the
// constructor takes a payload — a data constructor with one, a `type`'s, a named tuple's.
func (tc *TypeChecker) warnSpacedMinus(expr *ast.TupleLiteralExpr, name string) {
	if expr.SpacedMinus == "" {
		return
	}
	tc.addWarning(expr.GetLocation(), diag.CodeSpacedNegatedOperand,
		"`%s - %s` applies %s to `-%s`; it is not a subtraction. Write `%s(-%s)` for the payload, or `(%s) - %s` to subtract",
		name, expr.SpacedMinus, name, expr.SpacedMinus, name, expr.SpacedMinus, name, expr.SpacedMinus)
}

func (tc *TypeChecker) inferTupleLiteralExpr(expr *ast.TupleLiteralExpr) types.Type {
	name := expr.Name
	if name == "" {
		name = "?"
	}

	// A capitalized application like `Some(42)` parses as a named tuple literal,
	// but if its name is a data-type constructor it denotes that data type, not a
	// tuple. (Juxtaposition application `Some 42` was removed; call syntax is the
	// only applied-constructor form.) Resolve it the same way a nullary
	// constructor or the old `data_constructor_expr` did — by constructor name —
	// so `?`, `??`, and must-use see the owning data type (e.g. `Maybe`).
	if name != "?" {
		if decl, dt, isCtor := tc.declaringDataType(name, expr.GetLocation()); isCtor {
			// The constructor's declared payload field types (flat), so an untyped
			// literal argument (`B(3)` with `B(u8)`) takes the field's width instead
			// of promoting to i64 — the same context-directed propagation structs and
			// tuples get, and what the backend's tagged-union construction needs to
			// emit a correctly-typed payload.
			var declaredFields []types.Type
			var ctor types.DataTypeConstructor
			for _, c := range dt.Constructors {
				if c.Name == name {
					declaredFields = c.FieldTypes()
					ctor = c
					break
				}
			}
			// `Empty - 1` on a constructor with no payload can only have meant the
			// subtraction, so it is refused once, as that — not as a payload error beside a
			// negation of the wrong type (lyra-W033's note).
			if expr.SpacedMinus != "" && len(ctor.Params) == 0 {
				tc.addError(expr.GetLocation(), SeverityError,
					"`%s - %s` applies %s to `-%s`, and %s takes no payload: a constructor takes the operand written after it, so this is not a subtraction. Write `(%s) - %s` to subtract",
					name, expr.SpacedMinus, name, expr.SpacedMinus, name, name, expr.SpacedMinus)
				return dt
			}
			tc.warnSpacedMinus(expr, name)
			voidPayload := tc.checkConstructorArity(expr, name, ctor)
			// A *generic* data type's parameters are solved from the payload
			// arguments, the constructor-call analogue of solving a generic
			// function's variables from its call arguments — and the same unifier,
			// so "what does this type variable match" keeps one definition.
			// `Some(5)` binds t = i64 and the value is a `Maybe<i64>`.
			//
			// The declaration is the one the constructor resolved to, never the data type's
			// name looked up again: `shapes.Circle(2)` beside this module's own `Shape` found
			// shapes' constructor and then this module's type (10/29).
			subst := tc.solveDataTypeVars(decl, declaredFields, expr.Elements)
			// `Ok()` has no argument to solve its variable from: applied to nothing, the
			// payload is void, so the variable is void by the spelling itself.
			if voidPayload != "" {
				subst[voidPayload] = types.VoidType{}
			}
			// **A turbofish binds the parameters outright** (`Ok::<i64, string>(5)`), as
			// it does on a generic function: the written arguments win over the payload's
			// solve, and a payload that disagrees is refused against them below. Collected
			// all along and read by nothing until 09/28 — the E073 message suggests it.
			explicit := tc.applyConstructorTurbofish(expr, decl, subst)
			// Whether the payload alone pinned down every parameter. When it did
			// not, the context will (propagateInstantiation), and recording a width
			// derived from this partial solve would pre-empt it: solving promotes an
			// untyped literal to its default to unify, so `Ok(42)` would fix the
			// payload at i64 and then reject the `Result<u8, string>` it is being
			// returned as. An untyped leaf is therefore left untyped here, exactly as
			// an unannotated one is everywhere else, for the context to narrow.
			complete := decl != nil && len(subst) == len(decl.GenericParams)
			for i, elem := range expr.Elements {
				// A data constructor resolves by name regardless of whether its
				// payload type-checks (matching the previous data_constructor_expr
				// behavior), so a failed element is simply skipped, not fatal.
				//
				// The declared payload is a context for the value, exactly as a struct
				// field is. A **non-generic** data type never reaches solveDataTypeVars
				// — it returns early with no parameters to solve — so this is the first
				// and only place `Wrap(bag_new())` can be told what `Wrap` holds.
				// Guarded on the substitution having left nothing open, so an unsolved
				// variable is never offered as an expectation.
				var restoreExpected func()
				if i < len(declaredFields) {
					// An untyped lambda payload is elaborated from its field, as an
					// argument is from its slot: `Scope((_) => sheet)` against
					// `Scope((Theme) -> Sheet)` gets `_: Theme` and its return. A data type
					// with no parameters never reaches solveDataTypeVars' loop, so this is
					// the one place it can (10/27).
					tc.elaborateLambdaInScope(elem, substituteGenerics(declaredFields[i], subst))
					if want := substituteGenerics(declaredFields[i], subst); mentionsNoTypeVar(want) {
						restoreExpected = tc.pushExpectedType(want, elem.GetLocation())
					}
				}
				t := tc.inferExprType(elem)
				if restoreExpected != nil {
					restoreExpected()
				}
				if t == nil {
					continue
				}
				if i < len(declaredFields) {
					// Substituted before resolving, so a payload declared with a type
					// variable is recorded at the *concrete* type this instantiation
					// binds it to. Recording the variable itself would put a type with
					// no representation into the TypeTable, which the backend reads to
					// lower the payload.
					// Where the payload's width comes from decides whether it may be
					// recorded here. A **concrete** declared field (`Wrapped(u8)`,
					// `Pt(f64, f64)`) fixes it from the declaration, so narrowing to
					// it is right whatever the solve did. A field that is a **type
					// variable** takes its width from the substitution — and for an
					// untyped literal that substitution is the literal's own default,
					// this expression's guess rather than the program's decision. Such
					// a leaf is left untyped so a context can still narrow it, and the
					// node is marked so the context is allowed to (a complete solve
					// otherwise reads as settled). With no context the guess stands and
					// the leaf settles to the same default anyway.
					if !explicit && tc.fieldTakesWidthFromSolve(decl, declaredFields[i]) && tc.payloadIsAGuess(elem) {
						if complete {
							tc.markDefaultedConstruction(expr)
						}
						continue
					}
					expected := tc.resolveType(substituteGenerics(declaredFields[i], subst), elem.GetLocation())
					// **The payload is checked before it is recorded as the declared type.**
					// It was not: the record below was unconditional, so `N("y")` against
					// `data Num = N(i64)` type-checked and reached the backend as a string
					// stored into an i64 slot (refused there, rule 5), and `Full([1, 2])`
					// against a `[2]i64` payload was silently built fixed — the one position
					// the `#[…]` spelling did not decide (09/14). The generic path through a
					// context (stampDataConstruction) always checked; this is its twin.
					if mentionsNoTypeVar(expected) {
						if tc.reportArrayLiteralFlavor(elem, expected) {
							continue
						}
						tc.propagateExpectedType(elem, expected)
						tc.propagateInstantiation(elem, expected)
						// **A narrowed literal must still fit what it was narrowed to**, which
						// the assignability check below cannot answer: after the propagation
						// above, `Wrapped(300)` against a `u8` payload *has* a u8 holding 300,
						// and a u8 is assignable to a u8. It truncated to 44 and said nothing —
						// silent wrongness in the one position that had no check, while a
						// binding, a struct field, a tuple element, an array element and a
						// function argument all reported it.
						//
						// stampDataConstruction (propagate_instantiation.go) is this line's twin
						// and has always had it, which is why the *generic* spelling of the same
						// constructor caught what the concrete one missed: a solved payload is
						// narrowed there, and a concrete declared payload is narrowed here.
						// Same subject, same position — after the narrowing, before assignability.
						tc.checkLiteralRange(name, elem, expected)
						actual := tc.inferExprType(elem)
						if actual != nil && !tc.assignableValue(elem, actual, expected) {
							tc.addError(elem.GetLocation(), SeverityError,
								"%s: cannot assign %s to %s", name, actual, expected)
							continue
						}
						// **And the flavor**, both pairs of it — the concrete one and the
						// one that check exempts. This position had neither, so a plain
						// value in a `shared` payload (`Wrap(n)`) was recorded below as
						// the declared type and failed in the backend. It is the same
						// omission, in the same order, that the comment above records for
						// the literal's width: the list of positions that check is the
						// place to look when one of them does not.
						tc.checkAllocationCompat(actual, expected, elem.GetLocation(), name)
						tc.checkStoredFlavor(name, elem, actual, expected, elem.GetLocation())
						tc.typeTable.Set(elem, expected)
						continue
					}
					tc.propagateExpectedType(elem, expected)
					// A payload that is itself a construction narrows too, so a
					// concrete declared field reaches all the way down.
					tc.propagateInstantiation(elem, expected)
					tc.typeTable.Set(elem, expected)
				} else {
					tc.typeTable.Set(elem, promoteToDefault(t))
				}
			}
			if inst, ok := parameterizedResult(dt, decl, subst); ok {
				return inst
			}
			tc.recordPartialSolve(expr, subst)
			return dt
		}
	}

	if name == "?" {
		// Anonymous tuple: structural, so every element's type is required (no
		// declaration exists to fall back on for a failed element).
		elements := make([]types.Type, len(expr.Elements))
		// **The context reaches each element before it is inferred**, as an array
		// literal's does (inferArrayLiteralType): a construction inside solves against the
		// element it is wanted as. Without it `(9, Some(-3))` under `(u8, Maybe<i16>)`
		// solved `Some(-3)` alone, as `Maybe<i64>`, and assignability refused the tuple at
		// a binding, an argument and a `push` alike — before the annotation that settled
		// it was consulted — while `(9, None)`, left open, was accepted (10/16).
		elemContexts := tc.tupleElementContexts(len(expr.Elements), expr.GetLocation())
		for i, elem := range expr.Elements {
			restoreExpected := func() {}
			if elemContexts != nil {
				restoreExpected = tc.pushExpectedType(elemContexts[i], elem.GetLocation())
			}
			t := tc.inferExprType(elem)
			restoreExpected()
			if t == nil {
				return nil
			}
			if elemContexts != nil && elemContexts[i] != nil {
				var reported bool
				t, reported = tc.elementTakesContext(elem, t, elemContexts[i])
				// The element was refused for its context and said so; the literal has
				// failed, as an array literal's does, so the site that pushed the context
				// does not refuse it a second time.
				if reported {
					return nil
				}
			}
			// Keep an untyped leaf untyped (don't promote to i64/f64 here) so a
			// surrounding context — a tuple annotation, a data-ctor or struct tuple
			// field — can still narrow it via propagateExpectedType, mirroring how
			// inferArrayLiteralType keeps array elements untyped for annotation
			// widening. inferExprType already recorded the (untyped) leaf type; with
			// no narrowing context the no-annotation settle (promoteToDefault plus a
			// settling propagateExpectedType) fixes the default width later.
			elements[i] = t
		}
		return types.TupleType{Name: name, Elements: elements}
	}

	return tc.inferNamedTupleLiteralExpr(expr, name)
}

// inferNewtypeConstruction type-checks a newtype constructor call — `Cents(150)`, and
// the juxtaposed `Cents 150` the collector erases into the same node.
//
// **A newtype takes exactly one operand**, because it names exactly one base. That is
// the whole shape of the feature: `Cents(150)` says "this i64 is a Cents" and nothing
// else, which is why it needs no declaration of its own the way a named tuple's
// positional fields do.
//
// The operand is checked against the **base**, not against the newtype. That matters
// beyond pedantry: construction is precisely the act of turning a base value into a
// newtype value, so requiring the operand to already *be* a Cents would make the
// constructor useless — and it is what keeps the constructor working when implicit
// base → newtype assignment is refused, since the two questions are then different
// ones.
//
// Constraints are enforced through the constructor for free, by propagating the
// *newtype* onto the operand: propagateExpectedType's newtype arm runs
// checkNewtypeConstraints and then narrows the leaves to the base width, so
// `Percent(150)` is caught exactly as `let p: Percent = 150` is, and `Cents(150)` over
// a u8 base lowers its literal at u8.
func (tc *TypeChecker) inferNewtypeConstruction(expr *ast.TupleLiteralExpr, name string, ct *types.ConstrainedType, decl *ast.TypeDeclStmt) types.Type {
	if len(expr.Elements) != 1 {
		tc.addErrorCode(expr.GetLocation(), SeverityError, diag.CodeNewtypeConstructorCall,
			"%s is a `type` over %s, so it takes exactly one operand, not %d",
			name, ct.Type, len(expr.Elements))
		return nil
	}
	operand := expr.Elements[0]

	// A *generic* newtype's parameters are bound before anything else can be checked:
	// by an explicit turbofish (`Boxed<i64>(5)`), or solved from the operand — the same
	// ladder a named tuple's instantiation takes, sharing its solver, so `Boxed(5)` is
	// `Boxed<i64>` exactly as `Some(5)` is `Maybe<i64>` (an untyped operand promotes to
	// its default; a narrower instantiation is reached by saying so, `Boxed(u8(5))`).
	// The bound parameters then resolve through the same expansion the annotation form
	// uses, so everything downstream sees the substituted ConstrainedType it already
	// knows. Until 08/12 this arm was refused outright ("annotate instead") — the base
	// is a type variable, so there was nothing to check the operand against — but that
	// was a missing solver, not a missing answer.
	if len(decl.GenericParams) > 0 {
		var args []types.Type
		switch {
		case len(expr.GenericArguments) == len(decl.GenericParams):
			args = expr.GenericArguments
		case len(expr.GenericArguments) == 0:
			subst := tc.solveDataTypeVars(decl, []types.Type{ct.Type}, []ast.Expression{operand})
			for _, gp := range decl.GenericParams {
				bound, ok := subst[gp.Name]
				if !ok {
					// A parameter the base never mentions (`type Weird<t> = i64`)
					// cannot be solved from any operand; only the turbofish can bind it.
					tc.addErrorCode(expr.GetLocation(), SeverityError, diag.CodeNewtypeConstructorCall,
						"%s: cannot infer %s from the operand — write the type arguments (`%s<...>(...)`)",
						name, gp.Name, name)
					return nil
				}
				args = append(args, bound)
			}
		default:
			tc.addErrorCode(expr.GetLocation(), SeverityError, diag.CodeNewtypeConstructorCall,
				"%s: expected %d generic argument(s), got %d", name, len(decl.GenericParams), len(expr.GenericArguments))
			return nil
		}
		resolved := tc.resolveType(types.ParameterizedType{Name: name, TypeArguments: args}, expr.GetLocation())
		inst, ok := resolved.(*types.ConstrainedType)
		if !ok {
			// resolveType reports its own errors (an unknown argument type, say); an
			// expansion that is not a newtype past them would be a front-end bug.
			return nil
		}
		ct = inst
	}
	got := tc.inferExprType(operand)
	if got == nil {
		return nil
	}
	base := tc.resolveType(ct.Type, expr.GetLocation())
	if !isAssignable(got, base) {
		tc.addErrorCode(expr.GetLocation(), SeverityError, diag.CodeNewtypeConstructorCall,
			"cannot construct %s from %s: its base is %s", name, got, base)
		return nil
	}
	// The two halves are called separately rather than by propagating `ct` (whose arm
	// would do both), because that arm also enforces the *implicit* conversion rule —
	// and a constructor is the explicit form, so routing through it would have
	// `Cents(x)` refuse the very operand it exists to accept.
	tc.checkNewtypeConstraints(operand, ct)
	tc.propagateExpectedType(operand, base)
	tc.typeTable.Set(expr, ct)
	return ct
}

// reportAliasConstruction explains an alias applied to an operand (lyra-E064).
//
// Two messages, because there are two fixes. Where the aliased type is one a conversion
// can *name*, a width change is the only thing the wrapper could have meant, so the
// message hands over that spelling — `u64(n)` for `alias CULong = u64`. Where it is not
// (an alias for an array or a function type) there is no conversion to offer and none is
// needed, so the message says the operand is already of that type rather than leaving the
// author to guess at a wrapper that does not exist.
//
// The base is resolved first: an alias may name another named type, and reporting the
// unresolved name would tell the reader nothing they did not write.
func (tc *TypeChecker) reportAliasConstruction(expr *ast.TupleLiteralExpr, name string, decl *ast.TypeDeclStmt) {
	base := tc.resolveTypeIfKnown(decl.Type, expr.GetLocation())
	if spelling, ok := conversionSpellingFor(base); ok {
		tc.addErrorCode(expr.GetLocation(), SeverityError, diag.CodeAliasIsNotConstructible,
			"%s is an alias for %s and has no constructor — an alias is transparent, so a %s "+
				"value already has type %s. To convert, write `%s(...)`",
			name, base, base, name, spelling)
		return
	}
	tc.addErrorCode(expr.GetLocation(), SeverityError, diag.CodeAliasIsNotConstructible,
		"%s is an alias for %s and has no constructor — an alias is transparent, so the operand "+
			"already has that type. Drop the wrapper",
		name, base)
}

// conversionSpellingFor reports the name a conversion call would use for t, when there is
// one. It asks the two functions inferTypeConversion itself asks, so the message cannot
// name a spelling the conversion path would then refuse — the numeric widths, plus
// `string` and `bool`, which exist solely as a newtype's read-out spelling.
func conversionSpellingFor(t types.Type) (string, bool) {
	prim, ok := t.(types.PrimitiveType)
	if !ok {
		return "", false
	}
	spelling := string(prim.Name)
	if _, ok := numericPrimitiveByName(spelling); ok {
		return spelling, true
	}
	if _, ok := identityConversionTargetByName(spelling); ok {
		return spelling, true
	}
	return "", false
}

// inferNamedTupleLiteralExpr type-checks a named-tuple literal (`Point(3, 4)`).
// A named tuple is nominal (Pit-of-Success #8, todo.md: "positional nominal"),
// matching NamedStructType — so, mirroring inferStructInstanceExpr for structs,
// the literal must reference a declared named-tuple type (`tuple Point(i32,
// i32)`), and its shape (arity + element types, positionally) is validated
// against that declaration. Without this, TypesEqual's name-only comparison for
// TupleType would be unsound: two unrelated literals sharing a name could
// compare equal despite different shapes.
func (tc *TypeChecker) inferNamedTupleLiteralExpr(expr *ast.TupleLiteralExpr, name string) types.Type {
	tc.warnSpacedMinus(expr, name)
	decl, ok := tc.symTable.LookupTypeFrom(name, expr.GetLocation())
	if !ok {
		// A qualified name already refused (`shapes.Nope(1)`) says nothing more.
		if !tc.symTable.QualifiedFailed(expr.GetLocation()) {
			tc.addError(expr.GetLocation(), SeverityError, "undefined tuple type %q", name)
		}
		return nil
	}
	declType, ok := decl.Type.(types.TupleType)
	if !ok {
		// A newtype applied to an operand — `Cents(150)`, or the juxtaposed `Cents 150`,
		// which reaches here through the same collector path (the collector erases the
		// juxtaposed spelling into this same node, so both forms cost one arm).
		if ct, isNewtype := decl.Type.(*types.ConstrainedType); isNewtype {
			return tc.inferNewtypeConstruction(expr, name, ct, decl)
		}
		// A type **alias** applied to an operand. Transparent, so it declares no
		// constructor and there is nothing to construct — but "not a tuple type"
		// reports the *parse* (`Name(x)` is a tuple literal) rather than the language,
		// which is the wording lyra-E044's history records having already replaced once
		// for `newtype`. Reported here rather than left to fall through, because the
		// author reaching for `CULong(n)` has a specific wrong belief — that the alias
		// is nominal — and the fix depends on what it aliases.
		if decl.IsAlias {
			tc.reportAliasConstruction(expr, name, decl)
			return nil
		}
		tc.addError(expr.GetLocation(), SeverityError, "%s: not a tuple type", name)
		return nil
	}

	// Resolve the generic type parameters for this instantiation, mirroring
	// inferStructInstanceExpr: explicit turbofish args substitute positionally, and
	// with none each parameter is solved from the supplied elements (see below). A
	// parameter that nothing pins down is left unconstrained, and its elements are
	// checked leniently.
	genericParamNames := make(map[string]bool, len(decl.GenericParams))
	for _, p := range decl.GenericParams {
		genericParamNames[p.Name] = true
	}
	typeSubst := make(map[string]types.Type, len(decl.GenericParams))
	switch {
	case len(expr.GenericArguments) == len(decl.GenericParams):
		for i, param := range decl.GenericParams {
			typeSubst[param.Name] = expr.GenericArguments[i]
		}
	case len(expr.GenericArguments) == 0:
		// No turbofish: solve each parameter positionally from the supplied elements,
		// the same unification a data constructor's payload drives. The positional
		// analogue was previously deferred on the grounds that a tuple's positions
		// carry no field names to key inference on — but a data constructor is
		// positional too, so the rule is well defined and already in use: unify each
		// declared element type against its argument's inferred type. Without it a
		// generic named tuple was constructible but unusable, since `p.0` read back
		// the type *variable*.
		typeSubst = tc.solveDataTypeVars(decl, declType.Elements, expr.Elements)
	default:
		tc.addError(expr.GetLocation(), SeverityError,
			"%s: expected %d generic argument(s), got %d", name, len(decl.GenericParams), len(expr.GenericArguments))
		return nil
	}

	// On an arity mismatch there's no declared position to check each element
	// against, so — mirroring inferLambdaCall's argument-count check — report
	// the error and stop without inferring the elements at all.
	if len(expr.Elements) != len(declType.Elements) {
		tc.addError(expr.GetLocation(), SeverityError,
			"%s: expected %d element(s), got %d", name, len(declType.Elements), len(expr.Elements))
		return declType
	}

	for i, declaredElem := range declType.Elements {
		elemExpr := expr.Elements[i]
		// The declared element type is a context for the value written in it, as a
		// struct field is. A non-generic named tuple never reaches solveDataTypeVars,
		// so this is the only place `Pair(bag_new(), 1)` can be told what its first
		// position holds. Substituted first, and pushed only when nothing is left open.
		var restoreExpected func()
		if want := substituteGenerics(declaredElem, typeSubst); mentionsNoTypeVar(want) {
			restoreExpected = tc.pushExpectedType(want, elemExpr.GetLocation())
		}
		actual := tc.inferExprType(elemExpr)
		if restoreExpected != nil {
			restoreExpected()
		}
		if actual == nil {
			continue // failed to type-check; already reported
		}
		paramName := declaredElem.GetName()
		if sub, ok := typeSubst[paramName]; ok {
			declaredElem = sub
		} else if genericParamNames[paramName] {
			// Unbound generic parameter: accept any value. No expected type to
			// propagate against, so just settle the element to its own default
			// (matching how an anonymous tuple's elements are recorded).
			tc.typeTable.Set(elemExpr, promoteToDefault(actual))
			continue
		}
		// A size in a `const` parameter is solved like a type variable, and not by this
		// element's being the name of one.
		sizes := map[string]bool{}
		types.CollectSizeVars(declaredElem, sizes)
		if len(sizes) > 0 {
			declaredElem = substituteGenerics(declaredElem, typeSubst)
		}
		expected := tc.resolveType(declaredElem, elemExpr.GetLocation())
		// The declared element type completes the value's instantiation before it is
		// judged, for the reason the struct-field arm above gives.
		actualInContext, reportedByContext := tc.contextualType(elemExpr, expected, actual)
		if reportedByContext {
			continue
		}
		actual = actualInContext
		if !tc.assignableValue(elemExpr, actual, expected) {
			// Deferred to the context when the elements alone did not pin every
			// parameter down: the binding this element implies may be the *wrong*
			// one (`Pair<t, u>(t, t)` built as `Pair(40, "x")` solves `t = i64` from
			// the first element and then blames the second), and the annotation or
			// return type is what decides. propagateInstantiation re-checks against
			// it and reports there, so reporting here too would be one mistake twice.
			if len(typeSubst) == len(decl.GenericParams) {
				tc.addError(elemExpr.GetLocation(), SeverityError,
					"%s: element %d: cannot assign %s to %s", name, i+1, mismatchExpected(expected, actual), mismatchExpected(actual, expected))
			}
			continue
		}
		// Assignable: push the declared width onto an untyped literal leaf
		// (context-directed literal-width propagation — the same treatment
		// inferLambdaCall gives a call argument against its parameter type),
		// then record the declared type as the element's effective type,
		// mirroring how checkVarDecl records an annotation over the raw
		// inferred type.
		tc.propagateExpectedType(elemExpr, expected)
		tc.typeTable.Set(elemExpr, expected)
	}
	if inst, ok := parameterizedResult(declType, decl, typeSubst); ok {
		return inst
	}
	return declType
}

// resolveConstantInt returns the compile-time integer value of expr, if
// determinable. It looks through let-bound identifiers whose initializer is
// itself a constant integer expression.
func (tc *TypeChecker) resolveConstantInt(expr ast.Expression) (int64, bool) {
	switch e := expr.(type) {
	case *ast.IntegerLiteralExpr:
		return e.Int64()
	case *ast.NegationExpr:
		// So a constant negative index (`arr[-1]`) folds too — which is how the
		// index check can refuse it at compile time and name `from_end` (a negative
		// index no longer counts from the end as of 08/12).
		if v, ok := tc.resolveConstantInt(e.Operand); ok {
			return -v, true
		}
		return 0, false
	case *ast.IdentifierExpr:
		if _, isParam := tc.paramTypes[e.Name]; isParam && tc.paramAt(e.Name, e.GetLocation()) {
			return 0, false // a parameter's value is the caller's
		}
		sym, ok := tc.lookupAt(e.Name, e.GetLocation())
		if !ok {
			return 0, false
		}
		v, ok := sym.(*ast.VarDeclStmt)
		// **Only a binding that cannot change folds to its initializer.** A `var` may be
		// reassigned and a `let mut` may be written through `&mut` (measured: it prints the
		// written value), so for either the initializer says nothing about the value at the
		// use. Until 09/11 this folded any binding at all, so `var i = 5; i = 0; xs[i]` on
		// a three-element array was refused as "index 5 out of range" — a hard error on a
		// correct program, in every one of this function's five callers: the array and
		// negative-index checks, the slice-bound check, and the tuple index, which typed
		// `t[k]` by `k`'s initializer whatever `k` had become.
		if !ok || v.Value == nil || v.CanMutateInterior() {
			return 0, false
		}
		return tc.resolveConstantInt(v.Value)
	}
	return 0, false
}

func (tc *TypeChecker) inferIndexExpr(expr *ast.IndexExpr) types.Type {
	objectType := tc.inferExprType(expr.Object)
	indexType := tc.inferExprType(expr.Index)

	// **Indexing looks through a newtype**, the way the method fallback and the read-out
	// conversion already do: `type Sorted = []i64` is a `[]i64` at run time, so `s[0]`
	// is the base's index. Resolved first, since a binding's type can arrive as the bare
	// declared name rather than as a resolved `*ConstrainedType`.
	//
	// This used to happen by accident. An annotated binding's value node was re-recorded
	// with the *stripped* array type by literal propagation, so `s` read as `[]i64` and the
	// switch below matched — while the same value crossing a call boundary was still a
	// `Sorted` and failed assignability. Making the strip explicit here is what lets the
	// binding keep its wrapper (below, in propagateExpected) without breaking indexing.
	if objectType != nil {
		objectType = types.StripNewtype(tc.resolveTypeIfKnown(objectType, expr.GetLocation()))
	}

	if objectType == nil {
		return nil
	}

	if indexType != nil && !isIntType(indexType) {
		tc.addError(expr.GetLocation(), SeverityError,
			"index must be an integer, got %s", indexType)
		return nil
	}

	// A negative index is refused wherever it is provable, naming the spelling that
	// replaced it (08/12). It used to count from the end, Python-style, and that was
	// the audit's sharpest design finding: in the language whose thesis is
	// trap-over-silently-wrong, an index that underflows past zero — the most common
	// off-by-one there is — got a *valid read of the wrong element* instead of a
	// trap. `from_end(k)` is the explicit end-relative accessor now, and it keeps the
	// backward-walk performance the negative spelling was justified by. Provable →
	// compile error here; a runtime negative → the bounds trap, which the backends'
	// single unsigned compare catches for free.
	if idx, ok := tc.resolveConstantInt(expr.Index); ok && idx < 0 {
		if isIndexableForFromEnd(objectType) {
			tc.addError(expr.GetLocation(), SeverityError,
				"index %d is negative — an index does not count from the end; use `.from_end(%d)` for the %s value from the end",
				idx, -idx, ordinal(-idx))
			return nil
		}
	}

	switch t := objectType.(type) {
	case types.StaticArrayType:
		// A constant index outside [0, size) is a compile-time error; a runtime
		// index is bounds-checked in the backend. A `const` parameter's size (`[N]t`)
		// is not known until a call binds it, so nothing is refused inside the generic
		// body; each specialization's backend bounds check still applies.
		if idx, ok := tc.resolveConstantInt(expr.Index); ok && t.SizeVar == "" {
			if idx >= int64(t.Size) {
				tc.addError(expr.GetLocation(), SeverityError,
					"index %d out of range for array of size %d (valid indices are 0 to %d)",
					idx, t.Size, t.Size-1)
				return nil
			}
		}
		return t.ElementType
	case types.DynamicArrayType:
		return t.ElementType
	case types.PrimitiveType:
		if t.Name == types.String {
			return types.PrimitiveType{Name: types.Rune}
		}
		tc.addError(expr.GetLocation(), SeverityError,
			"cannot index into type %s", objectType)
		return nil
	case types.TupleType:
		idxVal, ok := tc.resolveConstantInt(expr.Index)
		if !ok {
			tc.addError(expr.GetLocation(), SeverityError,
				"tuple index must be an integer literal")
			return nil
		}
		idx := int(idxVal)
		if idx < 0 || idx >= len(t.Elements) {
			tc.addError(expr.GetLocation(), SeverityError,
				"tuple index %d out of range for tuple with %d elements", idx, len(t.Elements))
			return nil
		}
		return t.Elements[idx]
	default:
		tc.addError(expr.GetLocation(), SeverityError,
			"cannot index into type %s", objectType)
		return nil
	}
}

func (tc *TypeChecker) inferStructInstanceExpr(expr *ast.StructInstanceExpr) types.Type {
	// The name is either a struct type (`Point { … }`) or a data constructor with
	// an inline-record payload (`data Tree = … | Node { … }`, built as `Node { … }`).
	var decl *ast.TypeDeclStmt
	var structType types.NamedStructType
	// resultType is what the literal evaluates to: the struct itself for a real
	// struct, or the owning data type for an inline-record constructor.
	var resultType types.Type

	if d, ok := tc.symTable.LookupTypeFrom(expr.Name, expr.GetLocation()); ok &&
		// A struct literal *writes* the type's name, so the resolver's export rung does
		// not admit it — an unlisted import falls through to "undefined struct type"
		// with the import named, exactly as an unlisted function call reads.
		tc.symTable.ResolvedReachably(expr.Name, expr.GetLocation()) {
		// A union is built with the same braces and checked by its own rule: exactly
		// one member, because a union holds one.
		if ut, isUnion := d.Type.(types.UnionType); isUnion {
			return tc.inferUnionInstanceExpr(expr, ut)
		}
		st, ok := d.Type.(types.NamedStructType)
		if !ok {
			tc.addError(expr.GetLocation(), SeverityError, "%s: not a struct type", expr.Name)
			return nil
		}
		// A struct with no fields is built as `Marker {}` (10/29); it was refused here,
		// "no fields declared", for as long as the grammar could not declare one.
		decl, structType, resultType = d, st, st
	} else if dDecl, fields, dt, ok := tc.findInlineRecordConstructor(expr.Name, expr.GetLocation()); ok {
		// `Node { … }` where Node is a data constructor whose payload is an inline
		// record (anonymous struct). Check the supplied fields against the record's
		// fields; the literal evaluates to the owning data type. decl is the data
		// type's declaration so its generic parameters drive the same inference as
		// a generic struct (`data Box<t> = Wrap { value: t }`).
		decl = dDecl
		structType = types.NamedStructType{Name: expr.Name, Fields: fields}
		resultType = dt
	} else {
		if tc.symTable.QualifiedFailed(expr.GetLocation()) {
			return nil
		}
		tc.addError(expr.GetLocation(), SeverityError, "undefined struct type %q%s", expr.Name, tc.unimportedHint(expr.Name, expr.GetLocation()))
		return nil
	}

	// Resolve the generic type parameters for this instantiation.
	typeSubst := make(map[string]types.Type, len(decl.GenericParams))
	genericParamNames := make(map[string]bool, len(decl.GenericParams))
	for _, p := range decl.GenericParams {
		genericParamNames[p.Name] = true
	}
	// A record update's base is inferred first, once: its instantiation is the literal's
	// until a listed field says otherwise. `Box { b | tag: t }` on a `b: Box<e>` was
	// refused as "base struct has type Box<e>, expected Box" — the base compared with the
	// bare declaration — so no generic struct could be updated at all.
	var baseType types.Type
	if expr.BaseStruct != nil {
		baseType = tc.inferExprType(expr.BaseStruct)
		if pt, ok := tc.resolveType(baseType, expr.BaseStruct.GetLocation()).(types.ParameterizedType); ok &&
			len(expr.GenericArgs) == 0 && pt.Name == decl.Name &&
			len(pt.TypeArguments) == len(decl.GenericParams) {
			for i, param := range decl.GenericParams {
				typeSubst[param.Name] = pt.TypeArguments[i]
			}
		}
	}
	switch {
	case len(expr.GenericArgs) == len(decl.GenericParams):
		// Explicit turbofish arguments (`Point2::<i32> { … }`). This branch also
		// covers a non-generic struct, where both lengths are 0 and the loop is
		// a no-op.
		for i, param := range decl.GenericParams {
			typeSubst[param.Name] = expr.GenericArgs[i]
		}
	case len(expr.GenericArgs) == 0:
		// No turbofish: infer each type parameter from the value supplied for a
		// field declared with that parameter (`Point2 { x: 1, y: 2 }` infers
		// t = i64). A parameter with no inferable field stays unbound, and its
		// fields are checked leniently below.
		tc.inferStructGenericArgs(expr, structType, genericParamNames, typeSubst)
		tc.seedStructArgsFromExpected(decl, typeSubst, expr.GetLocation())
	default:
		tc.addError(expr.GetLocation(), SeverityError, "%s: expected %d generic arguments, got %d", expr.Name, len(decl.GenericParams), len(expr.GenericArgs))
		return nil
	}

	tc.applyDefaultFields(expr, structType, decl, typeSubst)

	// Build a quick name->type lookup for the declared fields, as declared and substituted.
	fieldTypes := make(map[string]types.Type, len(structType.Fields))
	declaredFieldTypes := make(map[string]types.Type, len(structType.Fields))
	for _, f := range structType.Fields {
		declaredFieldTypes[f.Name] = f.Type
		// Substituted *structurally*, not by looking the field's type name up in the
		// substitution: that only ever rewrote a field declared as a bare parameter, so
		// a field declared `Maybe<t>` kept its raw type variable and this check compared
		// against `Maybe<t>` — deferring to the context even where the fields had in
		// fact pinned `t` down.
		fieldTypes[f.Name] = substituteGenerics(f.Type, typeSubst)
	}

	// Check each field in the instance against the declared type and build a set of field names.
	fieldNames := make(map[string]struct{}, len(expr.Fields))
	for idx, f := range expr.Fields {
		name := f.Name
		if name == "" {
			name = structType.Fields[idx].Name
		}
		fieldNames[name] = struct{}{}
		expected, ok := fieldTypes[name]
		if !ok {
			tc.addError(expr.GetLocation(), SeverityError, "%s: unknown field %q", expr.Name, name)
			continue
		}
		// A field whose type still mentions a parameter we could not infer accepts
		// any value: an un-inferred parameter must not produce a spurious mismatch,
		// and the context may yet supply it (propagateInstantiation re-checks the
		// field once it does). Asked of the whole type, not just its name, so a
		// partly-substituted `Maybe<t>` is covered as well as a bare `t`.
		//
		// **Asked of the declared type, about the parameters left unsolved** — never of
		// the substituted one by name. A parameter solved to the enclosing function's own
		// variable of the same name (`Spec { on: Some(f) }` building a `Spec<e>` inside
		// `make<e>`) substitutes to a type still spelled `e`, which read as unsolved: the
		// field went unchecked, and the backend refused the store the check would have
		// settled (10/27).
		if mentionsGenericParam(declaredFieldTypes[name], unsolvedParams(genericParamNames, typeSubst)) {
			tc.elaborateLambdaInScope(f.Value, expected)
			tc.inferExprType(f.Value) // still record the value's type
			continue
		}
		// Resolve both sides: a field declared with a named-struct type is stored
		// as an UnresolvedType, which would otherwise never compare equal to the
		// inferred NamedStructType of a nested struct literal (`Point{...}`).
		expected = tc.resolveType(expected, f.Value.GetLocation())
		// A lambda's blanks are filled from the field, now that the substitution has
		// solved what it mentions — the return of `(v) => Width(v)` in a `(i64) -> e` field
		// is `Ev` once `e` is. The backend lowers a lambda value from its annotations, and
		// an unannotated return was "a lambda used as a value needs a return type
		// annotation" there, on a literal the typechecker had accepted.
		tc.elaborateLambdaInScope(f.Value, expected)
		// The declared field type is a **context for the value's inference**, not only
		// something to check it against afterwards — the same push an annotated binding,
		// a declared return and an argument slot each make (pushExpectedType). Without
		// it a generic call whose variables no *argument* reaches had nothing to seed
		// seedFromExpectedReturn: `Holder { b: bag_new() }` against a field declared
		// `Bag<string>` reported "cannot infer type variable t" and named the turbofish,
		// on a field whose declaration says exactly what it holds. It has to be pushed
		// around the inference rather than applied to the result, because a generic call
		// reports its own failure inside inferExprType — by the time the field type is
		// consulted the error is already filed, which is the reason checkVarDecl gives
		// for pushing the annotation there.
		restoreExpected := tc.pushExpectedType(expected, f.Value.GetLocation())
		actual := tc.resolveType(tc.inferExprType(f.Value), f.Value.GetLocation())
		restoreExpected()
		// The field's declared type also completes the value's *instantiation* before it
		// is judged — the same contextualType an annotated binding, a declared return and
		// an argument each run, and the one position that had never run it. Without it an
		// array literal whose elements only partly solved (`[Some(200), None]` against a
		// `[]Maybe<u8>` field) was compared against the join its elements made for
		// themselves and refused, naming a type nobody wrote.
		actualInContext, reportedByContext := tc.contextualType(f.Value, expected, actual)
		if reportedByContext {
			continue // the propagation named the offending value
		}
		actual = tc.resolveType(actualInContext, f.Value.GetLocation())
		if actual != nil && !tc.assignableValue(f.Value, actual, expected) {
			got, want, _ := mismatchNames(actual, expected)
			tc.addError(f.Value.GetLocation(), SeverityError, "%s.%s: cannot assign %s to %s", expr.Name, name, got, want)
		} else if actual != nil {
			// Assignable: push the declared field width onto an untyped literal
			// leaf (context-directed literal-width propagation — the same treatment
			// a named-tuple element and a call argument get against their declared
			// type), then record the declared type as the field's effective type.
			// Without this a narrow field's literal (`Node { value: 3 }` with
			// `value: u8`) stays untyped_int and the backend lowers it at the i64
			// default, mismatching the struct's i8 field.
			tc.propagateExpectedType(f.Value, expected)
			// Paired with the width push, and it had been missing: a named struct's
			// field was the one position where a literal too large for its type was
			// **not** an error, for integers as well as floats — `Point { n: 300 }`
			// with `n: u8` compiled and truncated. The anonymous-struct arm in
			// propagateExpectedType has always had this call; the named one never
			// did, which is hazard 8's exact shape (a list of aggregate forms with
			// one missing) in the walk whose header warns about it.
			tc.checkLiteralRange(expr.Name+"."+name, f.Value, expected)
			// **Before the Set below, which is what hid this.** Recording the declared
			// field type as the value's effective type is right for a width and wrong for
			// a flavor: it makes a plain binding stored into a `shared` field *read back*
			// as shared, so every later reader — including any check that consults the
			// table — agrees with a store the backend cannot do. Re-reading here catches
			// the construction that propagation just stamped and nothing else.
			// Both pairs, as the data-constructor payload does: this position called
			// neither check, so a `stack`-annotated value in a `shared` field was as
			// silent as an unannotated one.
			tc.checkAllocationCompat(actual, expected, f.Value.GetLocation(),
				expr.Name+"."+name)
			tc.checkStoredFlavor(
				expr.Name+"."+name, f.Value, actual, expected, f.Value.GetLocation())
			tc.typeTable.Set(f.Value, expected)
		}
	}

	// A generic type's construction evaluates to *that instantiation*, not to the
	// bare declaration: `Box { value: 5 }` is a `Box<i64>`. The substitution was
	// already solved above to check the fields, and discarding it is what made a
	// generic type unusable — the raw NamedStructType keeps `value: t`, so a field
	// read returned the type *variable* and an annotated binding compared the
	// declaration against the annotation and reported the tell-tale "cannot assign
	// Box to Box". Recording it as a ParameterizedType instead is what lets
	// resolveGenericAggregate (already wired into member access) substitute the field
	// types, and what gives the backend a distinct instantiation to lay out.
	if inst, ok := parameterizedResult(resultType, decl, typeSubst); ok {
		resultType = inst
	}

	if expr.BaseStruct != nil {
		// Record update syntax: the base struct supplies any fields not listed in
		// the update, so missing-field errors are suppressed for those.
		// We do verify that the base expression has the same struct type — the same
		// instantiation, for a generic one.
		want := types.Type(structType)
		if inst, ok := resultType.(types.ParameterizedType); ok {
			want = inst
		}
		if baseType != nil && !types.TypesEqual(tc.resolveType(baseType, expr.BaseStruct.GetLocation()), want) {
			tc.addError(expr.BaseStruct.GetLocation(), SeverityError,
				"%s: base struct has type %s, expected %s", expr.Name, baseType, structType)
		}
	} else {
		// Full struct literal: every field without a default must be supplied.
		for _, f := range structType.Fields {
			if _, ok := fieldNames[f.Name]; !ok {
				if f.DefaultValue != nil {
					continue
				}
				tc.addErrorCode(expr.GetLocation(), SeverityError, diag.CodeMissingStructField, "%s: missing field %q", expr.Name, f.Name)
			}
		}
	}

	return resultType
}

// findInlineRecordConstructor looks up a data constructor by name and, when its
// payload is a single inline record (anonymous struct), returns the data type's
// declaration, the record's fields, and the owning data type. Used so that
// `Node { … }` for a `data Tree = … | Node { … }` constructor type-checks like a
// struct literal but evaluates to the data type. Returns ok=false when no such
// constructor exists or its payload is not an inline record.
func (tc *TypeChecker) findInlineRecordConstructor(ctorName string, loc ast.Location) (*ast.TypeDeclStmt, []types.StructField, types.DataType, bool) {
	decl, dt, ok := tc.declaringDataType(ctorName, loc)
	if !ok {
		return nil, nil, types.DataType{}, false
	}
	for _, ctor := range dt.Constructors {
		if ctor.Name != ctorName {
			continue
		}
		if len(ctor.Params) == 1 {
			if anon, ok := ctor.Params[0].(types.AnonymousStructType); ok {
				return decl, anon.Fields, dt, true
			}
		}
		return nil, nil, types.DataType{}, false
	}
	return nil, nil, types.DataType{}, false
}

// inferStructGenericArgs infers a generic struct's type arguments from the
// values supplied to fields declared with a bare type parameter, writing the
// bindings into typeSubst. Used when a generic struct literal is written without
// a turbofish (`Point2 { x: 1, y: 2 }`): the value for the first field declared
// as `t` fixes `t`. Fields whose declared type is not a bare parameter, and
// parameters never matched by a field, are left for the caller to handle.
// parameterizedResult turns a generic declaration's construction result into the
// `Name<args…>` instantiation the substitution describes, pairing the declaration's
// parameters positionally with their solved types.
//
// It reports ok=false for a non-generic declaration (nothing to parameterize) and
// for a *partly* solved one — a parameter no field could pin down, which the field
// loop above already checks leniently. Fabricating an instantiation from a partial
// substitution would be worse than keeping the declaration: it would claim a
// precision the call site did not supply, and the missing argument is exactly what
// a turbofish is for.
func parameterizedResult(result types.Type, decl *ast.TypeDeclStmt, subst map[string]types.Type) (types.ParameterizedType, bool) {
	// **nil is a real state, not an impossible one.** LookupTypeFrom answers for the file
	// that asked, and it legitimately resolves nothing for a name that file cannot see.
	// This was reached with nil — a visibility-blind constructor scan handed the caller a
	// data type whose name the file could not name — and the deref below was a SIGSEGV out
	// of `lyrac`, and out of the LSP on every keystroke. declaringDataType closed that
	// route; the guard stays so a nil degrades to the unparameterized type rather than
	// crashing, which is the standing rule for a state the compiler did not expect.
	if decl == nil || len(decl.GenericParams) == 0 {
		return types.ParameterizedType{}, false
	}
	args := make([]types.Type, 0, len(decl.GenericParams))
	for _, p := range decl.GenericParams {
		arg, ok := subst[p.Name]
		if !ok || arg == nil {
			return types.ParameterizedType{}, false
		}
		args = append(args, arg)
	}
	return types.ParameterizedType{
		// The *declaration's* name, not result.GetName(): a TupleType renders its
		// full shape ("Pair(t, t)"), which would mangle into a nonsense instantiation
		// name and match no declaration. decl.Name is the bare name every lookup keys
		// on, and is correct for a struct, a named tuple, and a data type alike.
		Name:          decl.Name,
		TypeArguments: args,
		Allocation:    types.AllocationOf(result),
	}, true
}

func (tc *TypeChecker) inferStructGenericArgs(expr *ast.StructInstanceExpr, structType types.NamedStructType, genericParamNames map[string]bool, typeSubst map[string]types.Type) {
	declaredByName := make(map[string]types.Type, len(structType.Fields))
	for _, f := range structType.Fields {
		declaredByName[f.Name] = f.Type
	}
	// **A field whose type is already settled goes first, inferred in that type's
	// context**, and the rest in the order written once nothing settled is left. A generic
	// call whose variables no argument reaches needs the context while it is inferred:
	// `Host { cache: HashMap.new(), tag: 1 }` against `cache: HashMap<string, e>` was
	// "cannot infer type variables k, v" — inferred bare, first, before `tag` had solved
	// `e` (10/27). Settled is asked again after each field, since each solves more.
	//
	// **A field inferred before its type is settled is inferred quietly**, as
	// narrowToAssignedPlaces infers its places: the field loop after this infers every
	// value again, in the context the solve has settled by then, and reports there. Here
	// it is asked only for what it pins down, and a value that needs the context to be
	// typed at all — that `HashMap.new()`, when no other field had solved `e` first —
	// would otherwise report a failure the second inference does not have.
	pending := make([]int, 0, len(expr.Fields))
	for idx := range expr.Fields {
		pending = append(pending, idx)
	}
	for len(pending) > 0 {
		pick, context := 0, types.Type(nil)
		for j, idx := range pending {
			declared, ok := declaredByName[structFieldName(expr, structType, idx)]
			if !ok {
				continue
			}
			if want := substituteGenerics(declared, typeSubst); !mentionsGenericParam(want, genericParamNames) {
				pick, context = j, want
				break
			}
		}
		idx := pending[pick]
		pending = append(pending[:pick], pending[pick+1:]...)
		f := expr.Fields[idx]
		declared, ok := declaredByName[structFieldName(expr, structType, idx)]
		if !ok {
			continue
		}
		// A lambda takes what its field's type already states before it is inferred, as an
		// argument takes its slot's: `on_change: (v) => Width(v)` against `(i64) -> e` gets
		// `v: i64`, which the field says outright although `e` is what this walk is solving.
		// Only the concrete parts are written (elaborateLambda), so `e` is left to the body —
		// which is what solves it. Without this `v` was undefined, the parameter mentioning
		// no type variable notwithstanding (10/19).
		tc.elaborateLambdaInScope(f.Value, substituteGenerics(declared, typeSubst))
		var vt types.Type
		if context != nil {
			restoreExpected := tc.pushExpectedType(tc.resolveType(context, f.Value.GetLocation()), f.Value.GetLocation())
			vt = tc.inferExprType(f.Value)
			restoreExpected()
		} else {
			// Quiet: what it says is said by the field loop below, which infers it again —
			// so a value that said anything has its types forgotten (TypeTable.Journal).
			errorCount := len(tc.errors)
			mark := tc.typeTable.Journal()
			vt = tc.inferExprType(f.Value)
			tc.typeTable.EndJournal(mark, tc.addedErrorSince(errorCount))
			tc.errors = tc.errors[:errorCount]
		}
		if vt == nil {
			continue
		}
		// Unified structurally, not just when the field is declared as a *bare*
		// parameter. A field declared `Maybe<t>` or `[3]t` or `(t, i64)` pins `t` down
		// just as surely as one declared `t` does, and this is the same unifier a data
		// constructor and a generic call already use — so "what does this type variable
		// match" keeps one definition.
		unifyGenericTarget(declared, promoteToDefault(vt), genericParamNames, typeSubst)
	}
}

// seedStructArgsFromExpected binds the generic parameters the fields left unsolved from the
// context the literal sits in, when that context is an instantiation of the same type —
// `let a: Only<i64> = Only { cache: HashMap.new() }`, where no field solves `e` and the
// annotation says it. The rule seedFromExpectedReturn gives a call: what the values solved
// stands, and the context fills only what they did not (10/27).
//
// **Only where the two agree.** A field that disagrees with the context — `Tagged { value:
// "x" }` as a `Tagged<i64, bool>` — leaves the literal partly solved, as it was, for the
// context's own check to name the field (stampAggregate: "Tagged.value: cannot assign
// string to i64"). Seeding the rest would complete it as `Tagged<string, bool>`, and the
// caller would report only that the whole type differs.
func (tc *TypeChecker) seedStructArgsFromExpected(decl *ast.TypeDeclStmt, typeSubst map[string]types.Type, loc ast.Location) {
	if decl == nil || len(typeSubst) == len(decl.GenericParams) {
		return
	}
	want, ok := types.StripNewtype(tc.currentExpectedType()).(types.ParameterizedType)
	if !ok || want.Name != decl.Name || len(want.TypeArguments) != len(decl.GenericParams) {
		return
	}
	for i, p := range decl.GenericParams {
		if solved, ok := typeSubst[p.Name]; ok && !types.TypesEqual(solved, want.TypeArguments[i]) {
			return
		}
	}
	// A context naming the enclosing function's own variable is a context too
	// (rigidTypeVarsAt): `mk<e>() -> Cache<e>` returning `Cache { m: HashMap.new() }`.
	rigid := tc.rigidTypeVarsAt(loc)
	for i, p := range decl.GenericParams {
		if _, solved := typeSubst[p.Name]; !solved && isConcreteEnoughToElaborate(want.TypeArguments[i], rigid) {
			typeSubst[p.Name] = want.TypeArguments[i]
		}
	}
}

// structFieldName is the declared name of the literal's field at idx: its own, or the
// declaration's at that position when the literal is positional.
func structFieldName(expr *ast.StructInstanceExpr, structType types.NamedStructType, idx int) string {
	if name := expr.Fields[idx].Name; name != "" {
		return name
	}
	if idx < len(structType.Fields) {
		return structType.Fields[idx].Name
	}
	return ""
}

func (tc *TypeChecker) inferAnonymousStructInstanceExpr(expr *ast.AnonymousStructInstanceExpr) types.Type {
	if expr.BaseStruct != nil {
		return tc.inferAnonymousRecordUpdate(expr)
	}
	structTypeFields := tc.convertAnonymousStructFieldsToTypeFields(expr.Fields)
	structType := types.AnonymousStructType{
		Fields: structTypeFields,
	}

	return structType
}

// inferAnonymousRecordUpdate checks `{ base | f: v }`: the base must be an anonymous struct,
// each update must name one of its fields with a value that field can hold, and the result
// is the base's type. Until 09/13 the base was ignored and the result was the updates alone,
// so `{ p | x: 9 }` had no `y` — the named form (`P { base | f: v }`) was checked, this one
// was not.
func (tc *TypeChecker) inferAnonymousRecordUpdate(expr *ast.AnonymousStructInstanceExpr) types.Type {
	baseType := tc.inferExprType(expr.BaseStruct)
	if baseType == nil {
		return nil
	}
	base, ok := types.WithAllocation(baseType, types.Stack).(types.AnonymousStructType)
	if !ok {
		tc.addError(expr.BaseStruct.GetLocation(), SeverityError,
			"record update: base has type %s, which is not an anonymous struct", baseType)
		return nil
	}
	byName := make(map[string]types.Type, len(base.Fields))
	for _, f := range base.Fields {
		byName[f.Name] = f.Type
	}
	for _, f := range expr.Fields {
		want, known := byName[f.Name]
		if !known {
			tc.addError(f.Value.GetLocation(), SeverityError,
				"record update: %s has no field %q", baseType, f.Name)
			continue
		}
		got := tc.inferExprType(f.Value)
		if got == nil {
			continue
		}
		if !tc.checkStorable(f.Value, got, want, want, f.Value.GetLocation(), "field "+f.Name) {
			continue
		}
		tc.propagateExpectedType(f.Value, want)
		tc.propagateInstantiation(f.Value, want)
		tc.checkLiteralRange("field "+f.Name, f.Value, want)
	}
	return base
}

func (tc *TypeChecker) convertAnonymousStructFieldsToTypeFields(fields []ast.StructField) []types.StructField {
	// An anonymous struct has no declaration to read a field's type from, so its only
	// context is the ambient one — the annotation an enclosing binding pushed. It is
	// narrowed per field, by name, *before* the value is inferred, for the reason the
	// named-struct, named-tuple and data-payload positions each do the same: a generic
	// call reports its own failure inside inferExprType, so the context that arrives
	// afterwards (propagateExpectedType's anonymous-struct arm) is too late to help. That
	// arm narrows a literal's width, which survives being applied late; it cannot
	// un-report an error.
	want, _ := tc.currentExpectedType().(types.AnonymousStructType)
	byName := make(map[string]types.Type, len(want.Fields))
	for _, wf := range want.Fields {
		byName[wf.Name] = wf.Type
	}
	structTypeFields := make([]types.StructField, len(fields))
	for i, f := range fields {
		var restoreExpected func()
		if wf, ok := byName[f.Name]; ok && f.Value != nil {
			if resolved := tc.resolveTypeIfKnown(wf, f.Value.GetLocation()); mentionsNoTypeVar(resolved) {
				restoreExpected = tc.pushExpectedType(resolved, f.Value.GetLocation())
			}
		}
		structTypeFields[i] = types.StructField{
			Name: f.Name,
			Type: tc.inferExprType(f.Value),
		}
		if restoreExpected != nil {
			restoreExpected()
		}
	}
	return structTypeFields
}

// inferLambdaExprType returns a LambdaType for a bare lambda expression,
// recording it in the type table so subsequent uses of the same AST node
// are handled via the cache (first line of inferExprType).
// lambdaSignature builds a lambda's type from its declaration alone — parameter
// types and the declared return type — without checking its body. Call sites that
// only need the *signature* (an indirect call through a binding that holds a
// lambda) use this, so recording the callee's type cannot double-check a body the
// declaration path already checked.
func (tc *TypeChecker) lambdaSignature(lambda *ast.LambdaExpr) *types.LambdaType {
	tc.fillConstructorLambda(lambda)
	t := &types.LambdaType{
		ReturnType: types.ReturnType{Type: tc.resolveTypeIfKnown(lambda.ReturnType.Type, lambda.GetLocation())},
	}
	for _, p := range lambda.Parameters {
		t.Parameters = append(t.Parameters, types.ParameterType{
			Type:         tc.resolveType(p.Type, p.GetLocation()),
			DefaultValue: p.DefaultValue,
			Borrow:       p.TypeModifier,
		})
	}
	return t
}

func (tc *TypeChecker) inferLambdaExprType(lambda *ast.LambdaExpr) types.Type {
	// A lambda written where a function type is expected — a return's, most often — takes
	// that type's blanks as an annotated binding's lambda does (elaborateLambdaInScope); the
	// enclosing generics' variables count as types, less a call argument's open ones.
	if want := tc.currentExpectedType(); want != nil {
		tc.elaborateLambdaInScope(lambda, want)
	}
	t := tc.lambdaSignature(lambda)
	// A constructor no context could type has been refused, once; its body would only
	// report the parameters the program never wrote.
	if tc.constructorValueReported[lambda] {
		return nil
	}
	// Infer the return type from the body when the lambda carries no return
	// annotation (`(n: u8) => n`). Without this an unannotated lambda literal
	// has a nil (un-inferred) return type, so passing it where a concrete
	// function type is expected — e.g. `apply((n: u8) => n, 0)` against a
	// `(u8) -> u8` parameter — fails as `(u8) -> ?` vs `(u8) -> u8`. Multi-clause
	// lambdas (no single Body) are left un-inferred for now.
	if lambda.IsGenerator && lambda.Body != nil {
		// A `gen` body's value is nothing — it yields — so inferring the return from
		// the body would answer void for a function whose type is a sequence. The
		// annotation is required, and checkLambdaBody is what says so.
		tc.checkLambdaBody("lambda", lambda)
	} else if t.ReturnType.Type == nil && lambda.Body != nil {
		tc.withParamScope(lambda, func() {
			t.ReturnType.Type = tc.inferExprType(lambda.Body)
		})
	} else if lambda.Body != nil {
		// An *annotated* lambda in value position — `twice((y: i64) -> i64 => y + n, 1)`
		// — still needs its body checked: without it the body's expressions get no
		// recorded types at all, so nothing downstream can read them (the capture
		// analysis cannot type a captured binding, and the backend cannot lower the
		// body). The declaration path reaches checkLambdaBody through checkVarDecl,
		// which returns before ever inferring the lambda as an expression, so the two
		// paths are disjoint and this cannot double-report.
		tc.checkLambdaBody("lambda", lambda)
	}
	tc.typeTable.Set(lambda, t)
	if lambda.ConstructorValue != nil {
		tc.typeTable.Set(lambda.ConstructorValue, t) // what an editor hovering on `Width` reads
	}
	return t
}

// inferMemberExprType resolves member access (e.g. obj.field, obj.method())
// on struct types. It checks that the object is a struct, the field exists,
// and returns the field's type.
func (tc *TypeChecker) inferMemberExprType(m *ast.MemberExpr) types.Type {
	// `math.double` where `math` is an imported namespace, not a value. Checked first
	// because inferring the object would report the namespace as an undefined
	// identifier (see typechecker_modules.go).
	if t, _, handled := tc.moduleMemberType(m); handled {
		return t
	}
	if t, handled := tc.associatedFunctionValue(m); handled {
		return t
	}
	// The object is not the field's value: the context stays out of it, as out of a call's
	// receiver (inferMemberCall).
	var objType types.Type
	tc.withoutExpectedType(func() { objType = tc.inferExprType(m.Object) })
	// A field whose declared type is itself a named struct is stored as an
	// UnresolvedType (just the name), so member access on it (`line.start.x`)
	// would otherwise fall through to the non-struct error. Resolve the object
	// type through the symbol table first so nested-struct paths work.
	objType = tc.resolveType(objType, m.Object.GetLocation())
	// A generic struct instance (`Box<i64>`, or `Box<t>` for Self in an impl
	// body) arrives as a ParameterizedType; resolve it to the struct with its
	// type arguments substituted so its fields are visible. A field read needs no
	// trait dispatch, so resolving fully here (also improving the error message)
	// is safe.
	objType = tc.resolveGenericAggregate(objType, m.Object.GetLocation())
	fieldName := m.Property.Name

	// A **union** member read, before the struct rungs: it resolves the same way and
	// carries one extra obligation the struct path has no business knowing about — an
	// enclosing `unsafe`, because nothing records which member is live.
	if ut, ok := types.StripNewtype(objType).(types.UnionType); ok {
		return tc.inferUnionMemberRead(m, ut, fieldName)
	}
	if f, ok := structFieldByName(objType, fieldName); ok {
		// Resolve the field's own declared type: a field naming another declared
		// type is stored as an UnresolvedType, so reading it out unresolved meant
		// the *read* had a different type from the annotation it is assigned to
		// ("cannot assign Meters to i64" for a `dist: Meters` field, since one
		// side was the name and the other the resolved newtype).
		ft := tc.resolveTypeIfKnown(f.Type, m.GetLocation())
		tc.typeTable.Set(m, ft)
		return ft
	}

	switch t := objType.(type) {
	case types.NamedStructType:
		tc.addError(m.GetLocation(), SeverityError,
			"%s has no field %q", t.Name, fieldName)
	case types.AnonymousStructType:
		tc.addError(m.GetLocation(), SeverityError,
			"anonymous struct has no field %q", fieldName)
	default:
		// When the object type is nil (e.g. undefined identifier), don't
		// report a second error here — the undefined-identifier diagnostic
		// already explains the problem. inferMemberCall handles call-specific
		// errors for call sites where the object resolves but the field isn't callable.
		if objType != nil {
			tc.addError(m.GetLocation(), SeverityError,
				"member access on non-struct type %s%s", objType, tc.maybeReceiverHint(objType, m.GetLocation()))
		}
	}
	return nil
}

// inferTupleIndexExprType types positional tuple access (`pair.0`): the object
// must be a tuple, the index must be in range, and the result is that element's
// (resolved) type. Mirrors inferMemberExprType, but positional — the index is a
// number rather than a field name. Works for both named tuples (`Point(i32,
// i32)`) and anonymous ones (`(1, 2)`), since both carry Elements.
func (tc *TypeChecker) inferTupleIndexExprType(t *ast.TupleIndexExpr) types.Type {
	objType := tc.inferExprType(t.Object)
	// A tuple-typed field or binding may be recorded as an UnresolvedType (just
	// the name), so resolve through the symbol table first — same reason
	// inferMemberExprType does before a struct-field lookup.
	objType = tc.resolveType(objType, t.Object.GetLocation())
	// A generic named tuple's instantiation carries the type arguments; resolve it so
	// the indexed element is the argument's type rather than the type variable.
	objType = tc.resolveGenericAggregate(objType, t.Object.GetLocation())
	tup, ok := objType.(types.TupleType)
	if !ok {
		// A nil object type already produced its own diagnostic (e.g. undefined
		// identifier); don't pile on a second, less specific error.
		if objType != nil {
			tc.addError(t.GetLocation(), SeverityError,
				"tuple index access on non-tuple type %s", objType)
		}
		return nil
	}
	if t.Index < 0 || t.Index >= len(tup.Elements) {
		tc.addError(t.GetLocation(), SeverityError,
			"tuple index %d out of range (tuple has %d element(s))", t.Index, len(tup.Elements))
		return nil
	}
	elem := tc.resolveType(tup.Elements[t.Index], t.GetLocation())
	tc.typeTable.Set(t, elem)
	return elem
}

// addError reports a type error under the generic lyra-E001. **sev must be
// SeverityError**: a warning under E001 printed as `warning [lyra-E001]`, an error code
// on something that is not one, and five warnings went out that way until 10/06. A
// warning goes through addWarning, which cannot be called without a code;
// TestCodes_UncodedReportersTakeOnlyErrors (pkg/diagnostic) holds every call site to a
// literal SeverityError.
func (tc *TypeChecker) addError(loc ast.Location, sev Severity, format string, args ...any) {
	tc.addErrorCode(loc, sev, diag.CodeTypeError, format, args...)
}

// addWarning reports a warning under its own code — a lyra-W…, or the code of a rule
// whose severity depends on the reporting site (lyra-E009).
func (tc *TypeChecker) addWarning(loc ast.Location, code, format string, args ...any) {
	tc.addErrorCode(loc, SeverityWarning, code, format, args...)
}

// addErrorCode is addError with an explicit diagnostic code instead of the
// generic CodeTypeError, for checks that want a stable, distinguishable code.
func (tc *TypeChecker) addErrorCode(loc ast.Location, sev Severity, code, format string, args ...any) {
	tc.errors = append(tc.errors, TypeError{
		Location: loc,
		Severity: sev,
		Code:     code,
		Message:  fmt.Sprintf(format, sourceSpelled(args)...),
	})
}

// sourceSpelled renders each type among a message's arguments as a program writes it
// (types.Source): `[]u8`, not `DynamicArray<u8>`. Here rather than at each of the hundreds
// of call sites, which pass types to `%s` and would each be a place to forget. A type
// formatted into a string *before* it arrives is out of its reach — write the type itself
// as the argument.
func sourceSpelled(args []any) []any {
	out := make([]any, len(args))
	for i, a := range args {
		if t, ok := a.(types.Type); ok && t != nil {
			out[i] = types.Source(t)
			continue
		}
		out[i] = a
	}
	return out
}

// checkAllocationCompat verifies that owning a value of type from into a slot of
// type to does not silently cross a storage-flavor boundary (see
// allocationCompatible). On a concrete mismatch it emits lyra-E018 and returns
// false; otherwise returns true. subject names the binding/target for the
// message ("" to omit the prefix). Call only at owning sites, after isAssignable
// has confirmed the types are otherwise compatible.
func (tc *TypeChecker) checkAllocationCompat(from, to types.Type, loc ast.Location, subject string) bool {
	fromA, toA, mismatch := firstAllocationMismatch(from, to)
	if !mismatch {
		return true
	}
	prefix := ""
	if subject != "" {
		prefix = subject + ": "
	}
	tc.addErrorCode(loc, SeverityError, diag.CodeAllocationMismatch,
		"%scannot store a '%s' value where a '%s' value is expected; converting allocation is an explicit operation",
		prefix, fromA, toA)
	return false
}

// rootBindingIsMutable reports whether the binding an lvalue path is rooted at
// permits interior mutation — the predicate behind checkLValueAssignment's
// diagnostics, factored out so the `mut`-argument check (checkMutArgument) applies
// exactly the same rule: passing to a `mut` parameter is a write, so it must be
// governed by the same mutability as writing through the path directly.
func (tc *TypeChecker) rootBindingIsMutable(root *ast.IdentifierExpr) bool {
	if root.IsConst {
		return false
	}
	// A parameter shadows any outer binding of the same name, and is shadowed by a
	// local declared inside it, so it is consulted the way IdentifierExpr resolution
	// consults it (paramAt).
	isParam := tc.paramAt(root.Name, root.GetLocation())
	if mod, ok := tc.paramMods[root.Name]; ok && isParam {
		return paramAllowsInteriorMutation(mod)
	}
	if tc.patternBound[root.Name] && isParam {
		return false
	}
	if sym, ok := tc.lookupAt(root.Name, root.GetLocation()); ok {
		if decl, ok := sym.(*ast.VarDeclStmt); ok {
			return decl.CanMutateInterior()
		}
	}
	return true // unknown binding — another diagnostic already covers it
}

// checkInModule checks a top-level statement with the scope chain its own module sees:
// the module's scope, whose parent is the global one.
//
// This is what lets a name mean different things in different modules. A module's
// private declarations live only in its own scope, so a lookup from inside finds them
// while one from elsewhere falls through to the global scope, which holds only what
// modules export.
//
// The module comes from the statement's own file (ast.Location.File), so nothing needs
// threading through — the same property that lets a diagnostic name its file.
func (tc *TypeChecker) checkInModule(stmt ast.AstNode) {
	scope := tc.moduleScopeOf(stmt)
	if scope == nil {
		tc.checkNode(stmt)
		return
	}
	old := tc.scope
	tc.scope = scope
	tc.checkNode(stmt)
	tc.scope = old
}

// moduleScopeOf returns the scope of the module a node belongs to, or nil when there is
// no symbol table to ask.
func (tc *TypeChecker) moduleScopeOf(node ast.AstNode) *symbols.Scope {
	if tc.symTable == nil {
		return nil
	}
	return tc.symTable.ModuleScopeFor(tc.symTable.ModuleOfFile[node.GetLocation().File])
}

// expandParameterizedNewtype turns `Boxed<i64>` into the newtype's ConstrainedType with
// its base substituted, when the name declares a `newtype`. Reports false for anything
// else, including an unknown name.
//
// The constraints ride along unsubstituted: a `range(0..<=100)` bounds *values*, not
// types, so it means the same at every instantiation.
func (tc *TypeChecker) expandParameterizedNewtype(p types.ParameterizedType, loc ast.Location) (types.Type, bool) {
	decl, ok := tc.symTable.LookupTypeRef(p.Name, p.Key, loc)
	if !ok {
		return nil, false
	}
	ct, ok := decl.Type.(*types.ConstrainedType)
	if !ok {
		return nil, false
	}
	subst := ast.BindGenericParams(decl.GenericParams, p.TypeArguments)
	return &types.ConstrainedType{
		Name:        ct.Name,
		Type:        substituteGenerics(ct.Type, subst),
		Constraints: ct.Constraints,
	}, true
}

// checkNewtypeBaseIsStructural refuses a `newtype` whose base already has nominal
// identity — a struct, a `data` type, or a *named* tuple.
//
// The rule is structural-versus-nominal, not scalar-versus-compound. `newtype` exists to
// give identity to a type that has none: `type Meters = f64` makes an f64 that will
// not mix with other f64s, and `type Rgb = (u8, u8, u8)` does the same for an
// anonymous tuple. An array base earns its place the same way and is the only route to a
// *transparent* nominal array — `struct Matrix { cells: [16]f64 }` is a wrapper with a
// field, not an alias.
//
// A struct or `data` type is already its own type. Wrapping one yields a second name for
// an identity that exists, which is redundant with the three nominal declarations the
// language deliberately keeps distinct (todo.md's consistency section).
//
// **The implementation agreed with the rule before the rule was written**, which is the
// part worth keeping: a struct-based newtype could not be constructed by *any* spelling
// (`let w: W = Pt { … }` and a `-> W` return both rejected), and a data-based one
// type-checked and then crashed the backend with `data constructor "Red" did not record a
// data type`. Neither had ever been usable, so this refuses two forms rather than
// removing anything that worked.
// checkNewtypeCycles refuses every newtype whose base chain leads back to itself, before
// anything else in this pass resolves a type.
//
// **The alias-cycle guard does not cover this.** resolveTypeWith deliberately never descends
// into a ConstrainedType's base — a newtype is nominal, so resolving its *name* finishes
// once the newtype itself is in hand — so a cycle of newtypes never enters the resolution
// stack that guard watches. Nothing else looked, and `type A = B` beside `type B = A`
// was accepted.
//
// What then happened depended on which walk reached it first, and all of them are fatal:
// literalTakesShape and propagateExpected *recurse* on the resolved base, so `let a: A = 0`
// died with `fatal error: stack overflow`, while inferTypeConversion's and
// checkImplicitNewtypeReadout's `for` loops simply never terminated — a hung compiler, and
// a hung editor.
//
// **Guarding the walks was not the fix.** More than a dozen places in this package strip a
// newtype, and types.StripNewtype is used across the whole compiler; adding a visited set to
// each is a list nobody can finish. Making the *cycle* not survive resolution fixes all of
// them at once, which is why the name is recorded here and honoured at the one leaf every
// walk advances through.
//
// Both ends of a cycle are reported: each declaration is circular on its own terms, and an
// author fixing either one fixes the program.
func (tc *TypeChecker) checkNewtypeCycles() {
	keys := make([]string, 0, len(tc.symTable.Types))
	for k := range tc.symTable.Types {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		decl := tc.symTable.Types[k]
		ct, ok := decl.Type.(*types.ConstrainedType)
		if !ok {
			continue
		}
		if !tc.newtypeChainReturnsTo(ct, decl.GetLocation()) {
			continue
		}
		tc.circularNewtypes[ct.Name] = true
		tc.addError(decl.GetLocation(), SeverityError,
			"type %q is circular: its base leads back to itself", ct.Name)
	}
}

// newtypeChainReturnsTo walks a newtype's base chain and reports whether it comes back to a
// name it has already been through. The visited set is what makes this terminate on the very
// input it is looking for.
func (tc *TypeChecker) newtypeChainReturnsTo(ct *types.ConstrainedType, loc ast.Location) bool {
	seen := map[string]bool{ct.Name: true}
	cur := ct
	for {
		base, ok := tc.resolveTypeIfKnown(cur.Type, loc).(*types.ConstrainedType)
		if !ok {
			return false // the chain ends at a real base
		}
		if seen[base.Name] {
			return true
		}
		seen[base.Name] = true
		cur = base
	}
}

func (tc *TypeChecker) checkNewtypeBaseIsStructural(decl *ast.TypeDeclStmt, ct *types.ConstrainedType) {
	base := tc.resolveTypeIfKnown(ct.Type, decl.GetLocation())
	// Strip a chain of newtypes: `type B = A` over `type A = Pt` is the same
	// mistake one level down, and reporting it at B is where the author can fix it.
	base = types.StripNewtype(base)

	var kind, alternative string
	switch b := base.(type) {
	case types.NamedStructType:
		kind, alternative = "a struct", "declare the struct itself, or wrap a structural type instead"
	case types.DataType:
		kind, alternative = "a `data` type", "declare the `data` type itself — a sum type is already nominal"
	case types.TupleType:
		if types.IsAnonymousTupleName(b.Name) {
			// The one structural base the language already has a dedicated nominal
			// declaration for. `tuple Rgb(u8, u8, u8)` and `type Rgb = (u8, u8, u8)`
			// differ only in whether the name is a constructor — the named tuple
			// refuses `let c: Rgb = (1, 2, 3)`, the newtype refuses `Rgb(1, 2, 3)` —
			// which is two spellings of "give this product a name", the redundancy this
			// diagnostic exists to remove. A scalar, a string and an array keep the
			// newtype because nothing else names them: `struct Matrix { cells: [16]f64 }`
			// is a wrapper with a field, not an alias.
			tc.addErrorCode(decl.NameLocation, SeverityError, diag.CodeNominalNewtypeBase,
				"type %s: an anonymous tuple is named by declaring a tuple — write `tuple %s%s` instead, "+
					"which also gives %s a constructor",
				decl.Name, decl.Name, tupleParamList(b), decl.Name)
			return
		}
		kind, alternative = "a named tuple", "declare the named tuple itself"
	default:
		return
	}
	tc.addErrorCode(decl.NameLocation, SeverityError, diag.CodeNominalNewtypeBase,
		"type %s: %s is %s, which already has its own identity — a `type` over it adds a second name and nothing else; %s",
		decl.Name, base, kind, alternative)
}

// tupleParamList renders a tuple's elements as the parameter list of a `tuple`
// declaration, so the newtype diagnostic can show the line to write rather than
// describe it.
func tupleParamList(t types.TupleType) string {
	parts := make([]string, 0, len(t.Elements))
	for _, e := range t.Elements {
		parts = append(parts, fmt.Sprintf("%s", e))
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// mismatchNames is how a type-mismatch message names its two types: as String renders them,
// unless they render **identically** while being different types — two modules' `Point`s —
// in which case each is spelled with its module (types.IdentityString). "cannot assign Point
// to Point" names the mistake and hides it; "cannot assign two.Point to Point" is the fix.
// qualified reports which happened, for a caller that otherwise names a side its own way.
func mismatchNames(got, want types.Type) (g, w any, qualified bool) {
	if got == nil || want == nil || got.String() != want.String() {
		return got, want, false
	}
	gs, ws := types.IdentityString(got), types.IdentityString(want)
	if gs == ws {
		return got, want, false
	}
	return gs, ws, true
}

// mismatchExpected is one side of mismatchNames, for a message that names the two types in
// the other order: t as it should be named beside other.
func mismatchExpected(other, t types.Type) any {
	_, named, _ := mismatchNames(other, t)
	return named
}

// isSelfComparison reports whether a binary comparison has the same bare name on both
// sides — `x == x`, `x != x` — which for a float is the NaN test rather than an imprecise
// equality. One scope resolves one name to one binding, so the names agreeing is enough.
func isSelfComparison(expr *ast.BooleanBinaryOpExpr) bool {
	l, ok := expr.Left.(*ast.IdentifierExpr)
	if !ok {
		return false
	}
	r, ok := expr.Right.(*ast.IdentifierExpr)
	return ok && l.Name == r.Name
}

// isPlainLiteral reports whether e is a literal whose type needs nothing around it: a bool,
// a number, a character, or a string (an interpolated one is a node of its own).
func isPlainLiteral(e ast.Expression) bool {
	switch e.(type) {
	case *ast.BooleanLiteralExpr, *ast.IntegerLiteralExpr, *ast.FloatLiteralExpr,
		*ast.CharacterLiteralExpr, *ast.StringLiteralExpr:
		return true
	}
	return false
}

// reportUninferredParameter refuses a lambda parameter nothing gave a type — no
// annotation, and no context (a call's parameter type, a binding's annotation) to infer
// one from. Once per parameter, at the parameter.
func (tc *TypeChecker) reportUninferredParameter(p *ast.Parameter, name string) {
	if tc.uninferredParams == nil {
		tc.uninferredParams = map[*ast.Parameter]bool{}
	}
	if tc.uninferredParams[p] {
		return
	}
	tc.uninferredParams[p] = true
	tc.addError(p.GetLocation(), SeverityError,
		"cannot infer the type of parameter %q: nothing here says what it is — annotate it (`(%s: T) => …`), or pass the lambda where a function type is expected",
		name, name)
}
