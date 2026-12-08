package typechecker

import (
	"fmt"
	"github.com/Lyra-Language/lyra/pkg/typetable"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Lyra-Language/lyra/pkg/ast"
	diag "github.com/Lyra-Language/lyra/pkg/diagnostic"
	"github.com/Lyra-Language/lyra/pkg/types"
)

// withParamScope temporarily installs a parameter-type map for the duration of
// fn. This lets inferExprType resolve identifiers that name the lambda's
// parameters. An IdentifierPattern parameter is added directly; a destructured
// parameter (tuple, struct, or array pattern) with a type annotation has each
// of its names bound to the corresponding element/field type via
// walkDestructuredPattern — the parameter counterpart of
// checkDestructuringDecl's binding, except the type is already known
// statically from the annotation, so it can be done up front here rather than
// lazily during body-checking. An unannotated destructured parameter is
// silently skipped (there's no type to destructure against yet). Nested calls
// (e.g. a lambda inside a lambda) correctly save and restore.
//
// Each parameter's declared type is resolved through resolveType so that
// user-defined names (constrained types, structs, etc.) are expanded and
// unknown names emit an "unknown type" diagnostic.
func (tc *TypeChecker) withParamScope(lambda *ast.LambdaExpr, fn func()) {
	// A function boundary resets the unsafe context: only an `unsafe` function's body is
	// unsafe, and unsafe-ness does not leak in from an enclosing block — the same rule the
	// raw-pointer walk applies, kept identical because they are one policy reported in two
	// places.
	oldUnsafe := tc.inUnsafe
	tc.inUnsafe = lambda.IsUnsafe
	defer func() { tc.inUnsafe = oldUnsafe }()
	oldTypes, oldMods, oldBound := tc.paramTypes, tc.paramMods, tc.patternBound
	// A nested lambda is lexically inside the enclosing one, so it sees that
	// lambda's parameters too — start from them and let this lambda's own
	// parameters shadow. Replacing the map outright made an enclosing parameter
	// invisible in a nested body (`(n) -> … => (x) -> … => x + n` reported `n`
	// undefined), which stayed hidden while an annotated nested lambda's body was
	// never checked at all.
	tc.paramTypes = make(map[string]types.Type, len(oldTypes)+len(lambda.Parameters))
	tc.paramMods = make(map[string]types.TypeModifier, len(oldMods)+len(lambda.Parameters))
	// patternBound is copied and restored with them: it is a tag *on* these names, so
	// deleting a shadowed entry in place would erase an enclosing match arm's tag for
	// good rather than only for this body.
	tc.patternBound = make(map[string]bool, len(oldBound))
	maps.Copy(tc.paramTypes, oldTypes)
	maps.Copy(tc.paramMods, oldMods)
	maps.Copy(tc.patternBound, oldBound)
	oldConsts := tc.constParams
	tc.constParams = make(map[string]bool, len(oldConsts))
	maps.Copy(tc.constParams, oldConsts)
	defer func() { tc.constParams = oldConsts }()
	// A `const` generic parameter reads as a value of its declared type, in this body and the
	// lambdas inside it, shadowing a module `const` of its name as a parameter would.
	constNames := tc.bindConstParams(lambda.GenericParams)
	constNames = append(constNames, tc.bindConstParams(lambda.ImplConstParams)...)
	for _, p := range lambda.Parameters {
		if ip, ok := p.Pattern.(*ast.IdentifierPattern); ok {
			delete(tc.constParams, ip.Name)
			// Record the modifier even when the parameter has no type annotation,
			// so the interior-mutation check can attribute mutability to the param.
			tc.paramMods[ip.Name] = p.TypeModifier
			delete(tc.patternBound, ip.Name) // a parameter shadowing a pattern binding is a parameter
			if p.Type != nil {
				tc.paramTypes[ip.Name] = tc.resolveType(p.Type, p.GetLocation())
				tc.recordBindingType(ip, ip.Name, tc.paramTypes[ip.Name])
			}
			continue
		}
		if p.Type != nil {
			resolved := tc.resolveType(p.Type, p.GetLocation())
			before := len(tc.errors)
			tc.walkDestructuredPattern(p.Pattern, resolved, func(name string, typ types.Type) {
				tc.paramTypes[name] = typ
				tc.recordBindingType(p.Pattern, name, typ)
			})
			if !tc.addedErrorSince(before) {
				tc.requireIrrefutable(p.Pattern, resolved,
					"parameter pattern %s can fail to match, and a function cannot decline to be called; bind the parameter plainly and `match` on it in the body")
			}
		}
	}
	// The parameters' home is the lambda's own scope, where the collector registered them:
	// a `let`/`for` binding of the same name anywhere in the body sits in a scope nested
	// inside it, and shadows the parameter from its declaration on (localBindingAt).
	home, ok := tc.scopeTable.Get(lambda)
	if !ok {
		home = tc.scope
	}
	names := constNames
	for _, p := range lambda.Parameters {
		names = append(names, ast.PatternBoundNames(p.Pattern)...)
	}
	restoreHome := tc.installParamHome(home, names)
	tc.enterScope(lambda, fn)
	restoreHome()
	tc.paramTypes, tc.paramMods, tc.patternBound = oldTypes, oldMods, oldBound
}

// bindConstParams makes params' `const` parameters readable as values in the scope being set up,
// and answers their names.
func (tc *TypeChecker) bindConstParams(params []ast.GenericParam) []string {
	var names []string
	for _, gp := range params {
		if gp.IsConst {
			tc.paramTypes[gp.Name] = tc.resolveType(gp.ValueType, gp.Location)
			tc.constParams[gp.Name] = true
			delete(tc.patternBound, gp.Name)
			names = append(names, gp.Name)
		}
	}
	return names
}

// checkLambdaBody verifies that the lambda's body is consistent with the
// declared return type. It is a no-op when no return type is declared.
//
// For void functions it checks that no explicit `return <expr>` appears.
// For typed functions it checks that the body expression / every explicit
// return statement / the implicit last expression all match the declared type.
func (tc *TypeChecker) checkLambdaBody(funcName string, lambda *ast.LambdaExpr) {
	// A multi-clause function is a match on its parameters; rewrite it into one before
	// anything looks at the body, so the rest of this function — and every pass after it —
	// sees an ordinary lambda. See multi_clause.go for why this is a front-end elaboration.
	tc.desugarClauses(funcName, lambda)
	if tc.fillConstructorLambda(lambda); tc.constructorValueReported[lambda] {
		return
	}
	// Positional arguments fill left to right, so a defaulted parameter followed by one
	// without a default can never be called as written.
	tc.checkDefaultsAreTrailing(funcName, lambda)

	declaredReturn := lambda.ReturnType.Type
	// Track the enclosing return type so inferTryExpr can match a `?` operand's
	// kind (Result/Maybe) against it. Save/restore handles nested lambdas.
	prevRet := tc.enclosingRet
	ret := lambda.ReturnType
	tc.enclosingRet = &ret
	prevName := tc.enclosingFuncName
	tc.enclosingFuncName = funcName
	defer func() { tc.enclosingRet, tc.enclosingFuncName = prevRet, prevName }()
	// Always enter the param scope: withParamScope resolves every parameter
	// type annotation via resolveType, emitting "unknown type" for any name
	// that has no declaration. This must happen even when there is no return
	// type to check.
	tc.withParamScope(lambda, func() {
		// Resolve the declared return type so that user-defined names (structs,
		// data types, constrained types) compare equal to the resolved parameter
		// types produced by withParamScope. Without this, `(v: Vec2) -> Vec2 => v`
		// would compare NamedStructType("Vec2") against UnresolvedType("Vec2").
		// Use resolveTypeIfKnown (not resolveType) to avoid emitting a duplicate
		// "unknown type" diagnostic when the return annotation names an unknown type.
		//
		// declaredReturn is nil for an inferred-return function (`() => body`
		// with no `-> T`). The body is still walked below so body-level
		// diagnostics surface; only the return-type comparison is skipped.
		if declaredReturn != nil {
			declaredReturn = tc.resolveTypeIfKnown(declaredReturn, lambda.GetLocation())
		}

		_, isVoid := declaredReturn.(types.VoidType)
		// A `gen` body yields its elements and returns by finishing, so it is checked
		// as a void body — under the element type its `-> Seq<t>` names, which is what
		// every `yield` in it is checked against. The annotation is required: the
		// body's value says nothing about what it yields, and `Seq<t>` is the one
		// spelling (todo.md, "Lazy sequences", decided 09/08).
		if lambda.IsGenerator {
			isVoid = true
			elem, isSeq := seqElementType(declaredReturn)
			if !isSeq {
				tc.addError(lambda.GetLocation(), SeverityError,
					"%s: a `gen` function declares what it yields as `-> Seq<t>`", funcName)
			}
			prevGen := tc.enclosingGen
			tc.enclosingGen = &generatorContext{name: funcName, elem: elem}
			defer func() { tc.enclosingGen = prevGen }()
		}
		if lambda.Body != nil {
			if block, ok := lambda.Body.(*ast.BlockExpr); ok {
				if isVoid {
					tc.checkBlockVoidReturn(funcName, block)
				} else {
					// declaredReturn may be nil (inferred return); checkBlockReturn
					// still walks every statement, skipping only the return-type
					// comparison.
					tc.checkBlockReturn(funcName, block, declaredReturn)
				}
			} else if !isVoid {
				// Single-expression body: the expression value is the return value.
				tc.checkReturnValue(funcName, lambda.Body, lambda.Body.GetLocation(), declaredReturn)
			} else {
				// Single-expression body of a void function: the value is discarded, so it
				// is checked as a statement — an effectful call (`() -> void =>
				// print("x")`) is still validated and its argument types recorded. As a
				// value, a `match` body put every arm in value position, and an arm ending
				// in a one-armed `if` was refused as "`if` used as a value" in a function
				// whose value nobody wanted (09/28, Sheliak's `store`); the same `match`
				// inside a block was fine.
				tc.checkExprForEffect(lambda.Body)
			}
		}

		// Multi-clause body: each clause body is the return value.
		// For void functions the value is discarded, so no check is needed.
		if !isVoid {
			for _, clause := range lambda.LambdaClauses {
				clauseType := tc.inferExprType(clause.Body)
				if declaredReturn != nil && clauseType != nil && !tc.assignableValue(clause.Body, clauseType, declaredReturn) {
					tc.addError(clause.Body.GetLocation(), SeverityError,
						"%s: return type mismatch: expected %s, got %s",
						funcName, declaredReturn, clauseType)
				} else if declaredReturn != nil && clauseType != nil {
					tc.checkAllocationCompat(clauseType, declaredReturn, clause.Body.GetLocation(), funcName)
				}
			}
		}

		// Last, because it reads the types the walk above recorded: fill in a return
		// type that was never written.
		if lambda.ReturnType.Type == nil {
			tc.inferLambdaReturnType(funcName, lambda)
		}
	})
}

// inferLambdaReturnType fills in `lambda.ReturnType.Type` for a function written
// without `-> T`, from the type its body produces.
//
// **It writes to the AST node**, the same elaboration `contextual_lambda.go` performs
// for a lambda literal's missing annotations, and for the same reason: every later pass
// reads `ast.LambdaExpr.ReturnType`, so filling the blank once here means none of them —
// ownership, captures, the backend — needs a notion of an un-annotated function. Until
// 07/31/26 nothing did this, so `let sum = ((a, b): (i64, i64)) => a + b` type-checked
// and then failed the *build* with "needs a return type annotation", the same
// front-end-accepts-what-the-backend-refuses split that default params and multi-clause
// functions had.
//
// Scope, deliberately: the body's *value* is the return type. A body containing an
// explicit `return` is refused with a diagnostic asking for an annotation, because
// inferring it means joining several candidates and that is a design question of its own
// — what happens when they disagree, how a diverging `panic` arm participates — not
// something to settle silently here. The refusal is still an improvement: a front-end
// diagnostic naming the fix, where before there was a backend error naming an internal
// requirement.
func (tc *TypeChecker) inferLambdaReturnType(funcName string, lambda *ast.LambdaExpr) {
	if lambda.Body == nil || len(lambda.LambdaClauses) > 0 {
		return // a clause form is desugared before this; nothing to infer from
	}

	if stmt := explicitReturnIn(lambda.Body); stmt != nil {
		tc.addError(stmt.GetLocation(), SeverityError,
			"%s: a function with an explicit `return` needs a return type annotation — only a function whose body is its value can have one inferred",
			funcName)
		return
	}

	value := lambda.Body
	if block, ok := lambda.Body.(*ast.BlockExpr); ok {
		last, ok := blockValueExpr(block)
		if !ok {
			// A block that ends in something other than an expression has no value,
			// which is exactly what `void` means.
			lambda.ReturnType.Type = types.VoidType{}
			lambda.ReturnTypeInferred = true
			return
		}
		value = last
	}

	inferred, ok := tc.typeTable.Get(value)
	if !ok || inferred == nil {
		// Every branch empty: nothing to infer from, and nothing there to be a value.
		if branchesAreEmpty(value) {
			lambda.ReturnType.Type = types.VoidType{}
			lambda.ReturnTypeInferred = true
			return
		}
		// An untypable parameter was reported, and the body's type is lost with it: the
		// return type is that error's consequence, not a second one.
		for i := range lambda.Parameters {
			if tc.uninferredParams[&lambda.Parameters[i]] {
				return
			}
		}
		// The body was walked already, so a missing entry means inference could not
		// finish. The usual cause is self-recursion, where computing the return type
		// requires the return type — and a recursive function's callers need its
		// signature anyway, so that annotation is not a limitation to apologize for.
		//
		// It is *not* the only cause, which is why the message no longer states it as
		// one: a tail `if`/`match` used for effect records no type either, and reading
		// "a recursive function always needs one" on a plainly non-recursive function
		// sends the reader looking for recursion that is not there. (A tail **loop** was
		// the third case and is no longer one — blockValueExpr answers void for it.)
		tc.addError(lambda.GetLocation(), SeverityError,
			"%s: cannot infer the return type — annotate it (needed when a function calls "+
				"itself, or when its last expression produces no value)",
			funcName)
		return
	}
	lambda.ReturnType.Type = defaultUntyped(inferred)
	lambda.ReturnTypeInferred = true
}

// defaultUntyped resolves a literal's provisional type to the one it lowers as, so a
// recorded signature reads `i64` rather than "integer literal". Nothing else consumes an
// untyped type usefully — the backend already lays UntypedInt out as i64 — and leaving it
// in a *signature* would leak an inference artifact into every call site's comparison.
func defaultUntyped(t types.Type) types.Type {
	p, ok := t.(types.PrimitiveType)
	if !ok {
		return t
	}
	switch p.Name {
	case types.UntypedInt, types.UntypedSignedInt:
		return types.PrimitiveType{Name: types.Int64}
	case types.UntypedFloat:
		return types.PrimitiveType{Name: types.Float64}
	}
	return t
}

// branchesAreEmpty reports whether e is an `if` or `match` (a trailing `if let` being one)
// whose every path runs through a block holding nothing.
func branchesAreEmpty(e ast.Expression) bool {
	switch v := e.(type) {
	case *ast.BlockExpr:
		if len(v.Statements) == 0 {
			return true
		}
		last, ok := blockValueExpr(v)
		return ok && branchesAreEmpty(last)
	case *ast.IfExpr:
		return v.Else != nil && branchesAreEmpty(v.Then) && branchesAreEmpty(v.Else)
	case *ast.MatchExpr:
		for i := range v.MatchArms {
			if !branchesAreEmpty(v.MatchArms[i].Body) {
				return false
			}
		}
		return len(v.MatchArms) > 0
	}
	return false
}

// blockValueExpr returns the expression a block evaluates to — its final statement, when
// that is an expression statement.
func blockValueExpr(block *ast.BlockExpr) (ast.Expression, bool) {
	if len(block.Statements) == 0 {
		return nil, false
	}
	last, ok := block.Statements[len(block.Statements)-1].(*ast.ExpressionStmt)
	if !ok {
		return nil, false
	}
	// A **loop** is an expression in the AST but never produces a value: `break`
	// with a value is not implemented (the backend refuses it outright), so a
	// `for`/`for-in` in tail position leaves the block valueless — which is what
	// `void` means, and is the same answer as a block ending in a statement.
	//
	// Without this, a function whose body ends in a loop could not infer its return
	// type at all: the loop has no recorded type, so inference fell through to the
	// "annotate it" error, which additionally blamed *recursion* — a cause that has
	// nothing to do with it. `let main = () => { loop { … } }` is an ordinary shape,
	// and it is the shape a read-until-EOF program has.
	switch last.Expression.(type) {
	case *ast.LoopExpr, *ast.ForInLoopExpr:
		return nil, false
	}
	return last.Expression, true
}

// explicitReturnIn finds a `return` belonging to this body, or nil.
//
// It stops at a nested `LambdaExpr`: a `return` inside one belongs to *that* function,
// and counting it here would refuse to infer for an enclosing function that has no
// `return` of its own — `let f = (n: i64) => { let g = (m: i64) -> i64 => { return m }; g(n) }`.
func explicitReturnIn(body ast.Expression) *ast.ReturnStmt {
	var found *ast.ReturnStmt
	ast.WalkExpr(body,
		func(s ast.Statement) bool {
			if r, ok := s.(*ast.ReturnStmt); ok && found == nil {
				found = r
			}
			return true
		},
		func(e ast.Expression) bool {
			if _, isLambda := e.(*ast.LambdaExpr); isLambda {
				return false
			}
			return true
		},
	)
	return found
}

// checkBlockVoidReturn walks block reporting explicit `return <expr>` statements,
// which are illegal in a void function (bare `return` is allowed), and otherwise
// runs the full statement check on every statement so body-level diagnostics
// (interior mutation, must-use, etc.) surface. A void body has no typed implicit
// return, so even the final expression statement is checked for effect.
func (tc *TypeChecker) checkBlockVoidReturn(funcName string, block *ast.BlockExpr) {
	tc.enterScope(block, func() {
		for _, stmt := range block.Statements {
			switch s := stmt.(type) {
			case *ast.ReturnStmt:
				if s.Value != nil {
					tc.addError(s.GetLocation(), SeverityError,
						"%s: void function must not return a value", funcName)
				}
			case *ast.ExpressionStmt:
				tc.checkExpressionStmt(s)
			default:
				tc.checkNode(stmt)
			}
		}
	})
}

// checkBlockReturn walks the statements in block, checking:
//   - Every explicit ReturnStmt against declaredReturn.
//   - The last statement, when it is an ExpressionStmt, as an implicit return value.
//
// declaredReturn may be nil for an inferred-return function (`() => body` with
// no `-> T`). In that case the return-type comparison is skipped, but every
// statement is still walked so body-level diagnostics (const reassignment,
// interior mutation, must-use, …) surface just as they do for an annotated
// function.
//
// The block's own scope is entered for the duration so that variables declared
// inside the body (e.g. `let local: i32 = 5`) are visible to inferExprType.
// checkReturnValue checks one value against a function's declared return type. It
// is the single definition of what returning a value means, and every position that
// has one goes through it: a single-expression body, an explicit `return`, a block's
// trailing expression, and a trait-impl method's body.
//
// `loc` is separate from `value` because the two disagree about where to point — a
// `return` reports at the statement, a body expression at itself.
//
// The order is load-bearing, which is the reason to have one copy rather than four.
// contextualType runs *first* and may report on its own, and when it has, the
// coarser "return type mismatch" is suppressed: naming the offending value and then
// restating it as a whole-body mismatch is the same mistake twice. Only once the
// value is known assignable does the declared type act as its context — pushing its
// width onto untyped literal leaves so `() -> u8 => 5 + 3` lowers at u8, and
// stamping construction leaves with its allocation flavor so
// `(xs) -> shared List => match xs { … => Cons(…) }` builds shared nodes inside
// match arms. The allocation *check* is last, as a return hands its value to the caller.
//
// Written four times until 08/05, and the fourth had already drifted: the trait-impl
// copy did none of the propagation, so a method body's literals kept their default
// width where the identical free function's narrowed (hazard 8).
func (tc *TypeChecker) checkReturnValue(funcName string, value ast.Expression, loc ast.Location, declaredReturn types.Type) {
	// The declared return is a context for inferring the value, not only something to
	// check it against — see pushExpectedType. A generic callee whose variables live only
	// in its own return type is solvable here and nowhere else.
	restoreExpected := tc.pushExpectedType(declaredReturn, loc)
	valueType := tc.inferExprType(value)
	restoreExpected()
	valueType, reported := tc.contextualType(value, declaredReturn, valueType)
	if reported || declaredReturn == nil || valueType == nil {
		return
	}
	if !tc.assignableValue(value, valueType, declaredReturn) {
		tc.addError(loc, SeverityError,
			"%s: return type mismatch: expected %s, got %s", funcName, mismatchExpected(valueType, declaredReturn), mismatchExpected(declaredReturn, valueType))
		return
	}
	// A literal return value must fit the declared width — `() -> u8 => 300` had
	// been accepted and returned 44 (tracked open since 08/08; fixed with the
	// pattern-truncation family, 08/13, being its expression-position sibling).
	// The propagation below deliberately leaves an unfitting literal untyped,
	// expecting a *downstream* site to report it — and a return has no downstream,
	// so this is the same call the decl/reassign sites make, with the same dedup.
	tc.checkLiteralRange(funcName, value, declaredReturn)
	tc.propagateExpectedType(value, declaredReturn)
	tc.checkAllocationCompat(valueType, declaredReturn, loc, funcName)
}

func (tc *TypeChecker) checkBlockReturn(funcName string, block *ast.BlockExpr, declaredReturn types.Type) {
	tc.enterScope(block, func() {
		stmts := block.Statements
		for i, stmt := range stmts {
			// The tail may be an `if let … else …` standing for its value (block_tail.go);
			// rewritten here, where the statements before it have been checked. With no
			// return type written too: inference reads it as it reads an `if` (until 11/02
			// it was void, and its branches' value dropped in silence).
			if i == len(stmts)-1 && !isVoidType(declaredReturn) {
				if tail := tc.valueTail(block); tail != nil {
					stmt = tail
				}
			}
			switch s := stmt.(type) {
			case *ast.ReturnStmt:
				if s.Value == nil {
					tc.checkBareReturn(funcName, s, declaredReturn)
					continue
				}
				tc.checkReturnValue(funcName, s.Value, s.GetLocation(), declaredReturn)
			case *ast.ExpressionStmt:
				if i == len(stmts)-1 {
					// A loop that can finish as the body's last statement leaves the
					// function with no value on the path where it does. The generic
					// mismatch ("expected i64, got void") is true but names the wrong
					// thing; say what the shape is and what fixes it. A `loop { … }` with
					// no `break` is a `never`, and checkReturnValue accepts it below.
					if tc.tailLoopCanFinish(s.Expression) && declaredReturn != nil {
						tc.addError(s.GetLocation(), SeverityError,
							"%s: the body ends in a loop that can finish, so the function reaches its end without a value; end with an expression or a `return` (a `loop { … }` with no `break` never finishes and needs neither)",
							funcName)
						continue
					}
					// The last expression in a block is its implicit return value,
					// so it is being used (returned), not dropped.
					tc.checkReturnValue(funcName, s.Expression, s.GetLocation(), declaredReturn)
				} else {
					// A non-final expression statement is evaluated for effect and
					// its value discarded; run the full statement check so dropped
					// Result/Maybe values (must-use) and other diagnostics surface.
					tc.withoutExpectedType(func() { tc.checkExpressionStmt(s) })
				}
			default:
				// Type-check non-return, non-expression statements (e.g. VarDeclStmt)
				// so their initializer types are recorded in the TypeTable before
				// they may be referenced by later expressions in the same block. No
				// context: a statement is not the body's value (withoutExpectedType) —
				// this walk is checkBlock's twin, so the two keep the rule together.
				tc.withoutExpectedType(func() { tc.checkNode(stmt) })
				// **A statement as the body's last is no value**: the function reaches its
				// end without one, unless the statement cannot fall through. Accepted in
				// silence until 09/28 and refused by the backend ("block has no value").
				if i == len(stmts)-1 && declaredReturn != nil && !isVoidType(declaredReturn) &&
					!tc.stmtCannotFallThrough(stmt) {
					tc.addError(stmt.GetLocation(), SeverityError,
						"%s: the body ends in %s, so the function reaches its end without a value; end with an expression or a `return`%s",
						funcName, describeTailStatement(stmt), tc.tailStatementHint(stmt))
				}
			}
		}
	})
}

// tailLoopCanFinish reports whether expr is a loop that can fall through — the shape
// checkBlockReturn names specially. It checks the loop too, so its body is typed.
func (tc *TypeChecker) tailLoopCanFinish(expr ast.Expression) bool {
	switch e := expr.(type) {
	case *ast.LoopExpr:
		_, isVoid := tc.inferExprType(e).(types.VoidType)
		return isVoid
	case *ast.ForInLoopExpr:
		tc.inferExprType(e)
		return true
	}
	return false
}

// inferLambdaCall validates a call against a LambdaExpr (from a VarDeclStmt or
// direct lambda callee). calleeName is used in error messages.
func (tc *TypeChecker) inferLambdaCall(calleeName string, lambda *ast.LambdaExpr, call *ast.FunctionCallExpr) types.Type {
	// Fill any omitted trailing arguments from the declaration's defaults, before arity is
	// counted or the generic path is taken — both then see a call that passes everything
	// explicitly, and so does the backend. Idempotent, since the count matches afterwards.
	tc.applyDefaultArguments(lambda, call)
	// A *generic* callee's signature mentions type variables, which have to be
	// solved from this call's argument types before anything can be checked against
	// them — a declared `t` is assignable from nothing until it is bound. Solving
	// also produces the specialization the backend will emit, recorded per call site.
	if vars := tc.callSolvesTypeVars(lambda); len(vars) > 0 {
		return tc.inferGenericCall(calleeName, lambda, call, vars)
	}
	// Count required parameters (those without a default value).
	required := 0
	for _, p := range lambda.Parameters {
		if p.DefaultValue == nil {
			required++
		}
	}
	total := len(lambda.Parameters)
	got := len(call.Arguments)

	// A **variadic extern** takes at least its named parameters and then anything: the
	// arity ceiling is what `...` removes, and it is the only thing it removes. The floor
	// still holds, since C requires the named ones (they are how a `va_list` is started).
	if lambda.IsVariadic {
		if got < required {
			tc.addError(call.GetLocation(), SeverityError,
				"%s: expected at least %d argument(s), got %d", calleeName, required, got)
			return tc.resolveTypeIfKnown(lambda.ReturnType.Type, lambda.GetLocation())
		}
		tc.checkVariadicArguments(calleeName, lambda, call)
		return tc.resolveTypeIfKnown(lambda.ReturnType.Type, lambda.GetLocation())
	}

	if got < required || got > total {
		if required == total {
			tc.addError(call.GetLocation(), SeverityError,
				"%s: expected %d argument(s), got %d", calleeName, total, got)
		} else {
			tc.addError(call.GetLocation(), SeverityError,
				"%s: expected %d to %d argument(s), got %d",
				calleeName, required, total, got)
		}
		return tc.resolveTypeIfKnown(lambda.ReturnType.Type, lambda.GetLocation())
	}

	// A parameter's declared type is the argument's context, which for a lambda literal
	// means its parameter and return annotations — filled in before the loop below infers
	// anything, since inferring a lambda without them reports `undefined symbol` first.
	tc.elaborateLambdaArgsFromParams(lambda.Parameters, call.Arguments)

	// Check each argument's inferred type against the parameter's declared type.
	for i, arg := range call.Arguments {
		tc.checkNamedArgument(calleeName, lambda.Parameters[i], i, arg)
	}
	// And a C callback slot takes only a top-level function, whatever its type says.
	tc.checkCallbackArguments(calleeName, lambda, call)

	// `mut`/`ref` arguments are pointers to the caller's storage, so two of them
	// naming one binding alias — checked once for the whole call, since the rule is
	// about the argument list as a whole rather than any single argument.
	tc.checkExclusiveMutableBorrow(calleeName, lambda, call)

	// The declared return type is resolved (as the parameter types above already
	// are): a return type naming a declared type is stored as an UnresolvedType,
	// so an unresolved result compared unequal to the same type resolved from an
	// annotation — `let p: Point = mk()` reported "cannot assign Point to Point",
	// and the newtype analogue made a newtype unusable across any call boundary.
	return tc.resolveTypeIfKnown(lambda.ReturnType.Type, lambda.GetLocation())
}

// inferLambdaCallFromType validates a call against a LambdaType (used for
// member-expression callees and any future callable-type sites.
func (tc *TypeChecker) inferLambdaCallFromType(calleeName string, lambdaType *types.LambdaType, call *ast.FunctionCallExpr) types.Type {
	required := 0
	for _, p := range lambdaType.Parameters {
		if p.DefaultValue == nil {
			required++
		}
	}
	total := len(lambdaType.Parameters)
	got := len(call.Arguments)

	if got < required || got > total {
		if required == total {
			tc.addError(call.GetLocation(), SeverityError,
				"%s: expected %d argument(s), got %d", calleeName, total, got)
		} else {
			tc.addError(call.GetLocation(), SeverityError,
				"%s: expected %d to %d argument(s), got %d",
				calleeName, required, total, got)
		}
		return tc.resolveTypeIfKnown(lambdaType.ReturnType.Type, call.GetLocation())
	}

	// A signature reaching here is already substituted, so only a concrete slot is planted.
	tc.elaborateLambdaArgs(lambdaType.Parameters, call.Arguments, nil)
	for i, arg := range call.Arguments {
		param := lambdaType.Parameters[i]
		if param.Type == nil {
			continue
		}
		// The parameter type is the argument's context *while it is inferred*, as it is
		// at a direct call (checkNamedArgument) — not only afterwards, below. Without it
		// `xs.push(None)` into a `[]Maybe<u32>` could not tell what the `None` holds, and
		// `xs.push(Some(3))` settled on `Maybe<i64>` and was refused (found by
		// `std.sevenzip`'s CRC lists, 09/29).
		restoreExpected := tc.pushExpectedType(param.Type, arg.GetLocation())
		argType := tc.inferExprType(arg)
		restoreExpected()
		if argType == nil {
			continue
		}
		argType, reported := tc.contextualType(arg, param.Type, argType)
		if reported {
			continue
		}
		if !tc.assignableValue(arg, argType, param.Type) {
			got, want, _ := mismatchNames(argType, param.Type)
			tc.addError(arg.GetLocation(), SeverityError,
				"%s: argument %d: cannot assign %s to %s",
				calleeName, i+1, got, want)
			continue
		}
		// **The parameter type is this argument's context here too**, which this path did
		// not say until 09/24. It is the path a *builtin method* takes — `xs.push(v)` is a
		// LambdaType built from the receiver — so a construction passed to one never got
		// the parameter's allocation flavor: `xs.push(A(7))` into a `[]shared T` built the
		// value inline and the backend refused the store (`cannot store %T into
		// { i64, i64, %T }*`). Rule 9's "allocation flavor rides the expected type, and a
		// new context is one call to it", with this the context that was missing.
		tc.propagateExpectedType(arg, param.Type)
		// A call *through a function-typed value* is still an argument position, and a
		// literal too wide for the parameter is the same error here as at a direct call.
		// A function type has no parameter names to quote, so the subject is positional.
		tc.checkLiteralRange(
			fmt.Sprintf("%s: argument %d", calleeName, i+1), arg, param.Type)
		// The indirect path is the direct path's pair — hazard 8, and this check was
		// written on one side first.
		current := argType
		if updated, ok := tc.typeTable.Get(arg); ok {
			current = updated
		}
		tc.checkArgumentAllocation(
			fmt.Sprintf("%s: argument %d", calleeName, i+1), arg, current, param.Type)
	}

	return tc.resolveTypeIfKnown(lambdaType.ReturnType.Type, call.GetLocation())
}

// inferFunctionCallExpr checks argument count and types at a call site and
// returns the callee's declared return type (or nil when the callee is unknown
// or has no declared return type). Handles identifier callees, direct lambda
// expressions, member-expression callees (method calls), and fully-qualified
// trait-method-path callees (TraitName::method(...)).
// callableSignature is the signature a call-through-value goes through: newtypes are
// stripped, because **a call is a use-form of the base exactly as indexing is** —
// `h(5)` on a `type Handler = (i64) -> i64` value dispatches through the base's
// signature the same way `b[0]` on a `type Bag = []string` indexes the base's
// elements, via the same one answer (stripNewtypeResolving). Without this rung a
// function-type newtype was call-dead in every position — binding, parameter, struct
// field — which made it write-only in practice (08/28).
func (tc *TypeChecker) callableSignature(t types.Type, loc ast.Location) (*types.LambdaType, bool) {
	lt, ok := tc.stripNewtypeResolving(t, loc).(*types.LambdaType)
	return lt, ok && lt != nil
}

func (tc *TypeChecker) inferFunctionCallExpr(call *ast.FunctionCallExpr) types.Type {
	// Defensive: a malformed callee (e.g. `f.()` — a member expression with no
	// property) can collect to a nil expression on some paths; the collector emits
	// its own diagnostic, so return without dereferencing it (calling GetName on a
	// nil callee in the default arm below crashed lyrac check).
	if call.Function == nil {
		return nil
	}
	switch callee := call.Function.(type) {
	case *ast.IdentifierExpr:
		return tc.inferIdentifierCall(callee, call)
	case *ast.LambdaExpr:
		return tc.inferDirectLambdaCall(callee, call)
	case *ast.MemberExpr:
		return tc.inferMemberCall(callee, call)
	case *ast.TraitMethodPathExpr:
		return tc.inferTraitMethodPathCall(callee, call)
	default:
		// Any other expression is callable when it *evaluates to* a function —
		// `fs[1](5)` on an array of closures, or a call returning one. The value's
		// LambdaType carries the full signature, so the call is checked against it
		// exactly as a call through a function-typed parameter is.
		if calleeType := tc.inferExprType(call.Function); calleeType != nil {
			if lt, ok := tc.callableSignature(calleeType, call.GetLocation()); ok {
				return tc.inferLambdaCallFromType(call.Function.GetName(), lt, call)
			}
		}
		tc.addError(call.GetLocation(), SeverityError,
			"cannot call %s expression", call.Function.GetName())
		return nil
	}
}

// inferTraitMethodPathCall type-checks a fully-qualified trait method call
// (`Show::show(n)`). Unlike a `.`-call, the receiver is an ordinary first
// element of call.Arguments (there is no object to imply it), so its type
// drives dispatch and the whole parameter list — including Self — lines up
// directly against call.Arguments.
func (tc *TypeChecker) inferTraitMethodPathCall(path *ast.TraitMethodPathExpr, call *ast.FunctionCallExpr) types.Type {
	trait, ok := tc.symTable.LookupTraitFrom(path.TraitName, path.GetLocation())
	if !ok {
		if tc.reportPrivateType(path.TraitName, call.GetLocation()) {
			return nil
		}
		tc.addError(call.GetLocation(), SeverityError, "unknown trait %q", path.TraitName)
		return nil
	}
	// A method whose first parameter is not `Self` has no receiver to dispatch on —
	// `from_json: (JsonValue) -> Maybe<Self>`, `zero: () -> Self` — so the impl is chosen
	// from what the result is expected to be.
	if tm := findTraitMethod(trait, path.Method.Name); tm != nil && tm.Signature != nil && !receiverFirst(tm.Signature) {
		return tc.inferReturnDirectedTraitCall(trait, tm, path, call)
	}
	if len(call.Arguments) == 0 {
		tc.addError(call.GetLocation(), SeverityError,
			"%s::%s: expected a receiver argument", path.TraitName, path.Method.Name)
		return nil
	}
	receiverType := tc.inferExprType(call.Arguments[0])
	if receiverType == nil {
		return nil
	}
	// A bare literal receiver (`Pair::pair(1, 2)`) dispatches at the literal's default
	// width, as a binding of it would.
	receiverType = tc.resolveType(promoteToDefault(receiverType), call.Arguments[0].GetLocation())

	matches := tc.resolveTraitMethod(receiverType, path.Method.Name, path.TraitName)
	if len(matches) == 0 {
		tc.addError(call.GetLocation(), SeverityError,
			"no implementation of %s::%s for %s", path.TraitName, path.Method.Name, receiverType)
		return nil
	}
	// requiredTrait already narrows resolveTraitMethod to one trait, and a
	// well-formed program has at most one impl of a given trait for a given
	// concrete type, so matches[0] is unambiguous here.
	qualifiedName := path.TraitName + "::" + path.Method.Name
	return tc.inferResolvedTraitMethodCall(qualifiedName, matches[0], call, nil)
}

// receiverFirst reports whether a trait method's first parameter is `Self` (bare or
// applied) — the shape a `.`-call and an ordinary `Trait::method(receiver, …)` dispatch on.
func receiverFirst(sig *types.LambdaType) bool {
	if len(sig.Parameters) == 0 {
		return false
	}
	_, isSelf := sig.Parameters[0].Type.(types.SelfType)
	return isSelf
}

// inferReturnDirectedTraitCall type-checks `Trait::method(…)` for a method with no
// receiver: `Self` is solved by unifying the declared return type against the context the
// call sits in (`let port: i64 = FromJson::from_json(v)` picks the `i64` impl), or, failing
// that, from an argument whose parameter mentions `Self`. With neither there is nothing to
// choose by, and the call is refused naming the fix.
//
// Inside a generic body `Self` may solve to a bound variable (`required<t> where t:
// FromJson`); then the call is abstract, like a `.`-call on a `t` receiver
// (dispatchViaGenericBound): a candidate per implementing type is published, and the
// solved variable is recorded (SetBoundSelf) so the backend can key the candidate by the
// specialization's type, having no receiver expression to read one from.
func (tc *TypeChecker) inferReturnDirectedTraitCall(trait *ast.TraitDeclStmt, tm *ast.TraitMethod, path *ast.TraitMethodPathExpr, call *ast.FunctionCallExpr) types.Type {
	qualified := path.TraitName + "::" + path.Method.Name
	loc := call.GetLocation()
	abstract := substituteSelf(tm.Signature, types.GenericType{Name: selfVar})
	vars := map[string]bool{selfVar: true}
	seed := map[string]types.Type{}
	if want := tc.currentExpectedType(); want != nil && abstract.ReturnType.Type != nil {
		if !unifyGenericTarget(tc.resolveTypeIfKnown(abstract.ReturnType.Type, loc), want, vars, seed) {
			delete(seed, selfVar)
		}
	}
	for i, p := range abstract.Parameters {
		if seed[selfVar] != nil {
			break
		}
		if i >= len(call.Arguments) || p.Type == nil {
			continue
		}
		mentioned := map[string]bool{}
		collectTypeVars(p.Type, mentioned)
		if !mentioned[selfVar] {
			continue
		}
		if argT := tc.inferExprType(call.Arguments[i]); argT != nil {
			if !unifyGenericTarget(tc.resolveTypeIfKnown(p.Type, loc), argT, vars, seed) {
				delete(seed, selfVar)
			}
		}
	}
	self := seed[selfVar]
	if self == nil {
		tc.addError(loc, SeverityError,
			"%s takes no receiver, so its impl is chosen by what the result is used as, and nothing here says; give the result a type, as in `let x: T = %s(…)`",
			qualified, qualified)
		return nil
	}
	if g, isVar := self.(types.GenericType); isVar {
		if !slices.Contains(tc.genericBounds[g.Name], path.TraitName) {
			tc.addError(loc, SeverityError,
				"%s: the result is a %s, which has no `where %s: %s` bound", qualified, g.Name, g.Name, path.TraitName)
			return nil
		}
		tc.methodTable.SetBound(call, typetable.BoundMethodRef{Trait: path.TraitName, Method: path.Method.Name, Key: tc.symTable.DeclKey(trait)})
		tc.publishBoundCandidates(call, path.TraitName, path.Method.Name)
		tc.methodTable.SetBoundSelf(call, g)
		return tc.inferLambdaCallFromType(qualified, substituteSelf(tm.Signature, g), call)
	}
	// Solved from an argument that is a bare literal, `Self` is the literal's default
	// width, as a binding of it would be.
	self = tc.resolveType(promoteToDefault(self), loc)
	matches := tc.resolveTraitMethod(self, path.Method.Name, path.TraitName)
	if len(matches) == 0 {
		tc.addError(loc, SeverityError,
			"no implementation of %s for %s, the type the result is used as", qualified, self)
		return nil
	}
	// A trait implemented several times for the type at different arguments (`From<A>`
	// and `From<B>` for `High`) is told apart by what the arguments accept.
	if len(matches) > 1 {
		matches = tc.matchesAcceptingArguments(matches, call)
		if len(matches) != 1 {
			tc.addError(loc, SeverityError,
				"%s for %s is ambiguous: %d impls could take these arguments", qualified, self, len(matches))
			return nil
		}
	}
	return tc.inferResolvedTraitMethodCall(qualified, matches[0], call, nil)
}

// matchesAcceptingArguments keeps the resolved methods whose parameters accept the call's
// arguments as inferred, for a trait implemented more than once for one type.
func (tc *TypeChecker) matchesAcceptingArguments(matches []resolvedTraitMethod, call *ast.FunctionCallExpr) []resolvedTraitMethod {
	var kept []resolvedTraitMethod
	for _, m := range matches {
		if m.Signature == nil || len(m.Signature.Parameters) != len(call.Arguments) {
			continue
		}
		ok := true
		for i, p := range m.Signature.Parameters {
			argT := tc.inferExprType(call.Arguments[i])
			if argT == nil || p.Type == nil {
				continue
			}
			if !isAssignable(argT, tc.resolveTypeIfKnown(p.Type, call.GetLocation())) {
				ok = false
				break
			}
		}
		if ok {
			kept = append(kept, m)
		}
	}
	return kept
}

// inferIdentifierCall resolves the identifier in scope and validates the call
// against a LambdaExpr found as a VarDeclStmt value.
func (tc *TypeChecker) inferIdentifierCall(ident *ast.IdentifierExpr, call *ast.FunctionCallExpr) types.Type {
	// `Type.name(…)` already rewritten, and checked again: a generic literal's fields are
	// inferred twice. Its name is in no scope, so the declaration recorded the first time answers.
	if ident.FromMethodCall {
		if fn, ok := tc.typeTable.Callee(call); ok && fn.AssociatedTo != nil {
			return tc.inferLambdaCall(ident.Name, fn, call)
		}
	}
	// A parameter shadows any outer binding of the same name, and a local declared
	// inside it shadows the parameter (paramAt, mirroring the IdentifierExpr
	// resolution in inferExprType). A function-typed parameter is callable —
	// `f(x)` where `f: (u8) -> u8` — so validate the call against its lambda-type
	// signature.
	if pt, ok := tc.paramTypes[ident.Name]; ok && tc.paramAt(ident.Name, ident.GetLocation()) {
		if lt, ok := tc.callableSignature(pt, call.GetLocation()); ok {
			// Record the callee's own type: a call through a function *value* is
			// lowered as an indirect call, and the signature to call through comes
			// from this node's recorded type — the **stripped** signature for a
			// newtype-typed parameter, since that is what the backend calls
			// through (a newtype shares its base's representation). Nothing else
			// infers a callee identifier — the resolution above is structural,
			// not by inference.
			tc.typeTable.Set(ident, lt)
			return tc.inferLambdaCallFromType(ident.Name, lt, call)
		}
		tc.addError(call.GetLocation(), SeverityError,
			"identifier %q is not callable (type %s)", ident.Name, pt)
		return nil
	}

	sym, ok := tc.lookupAt(ident.Name, ident.GetLocation())
	if !ok {
		// A compiler-provided free function (print/println) — consulted only after
		// scope resolution misses, so a user binding of the same name shadows it.
		if isBuiltinPrintFn(ident.Name) {
			return tc.inferPrintCall(ident.Name, call)
		}
		if isBuiltinPanicFn(ident.Name) {
			return tc.inferPanicCall(call)
		}
		if isBuiltinReadLineFn(ident.Name) {
			return tc.inferReadLineCall(call)
		}
		if isBuiltinDirNamesFn(ident.Name) {
			return tc.inferDirNamesCall(call)
		}
		if isBuiltinBaseReadoutFn(ident.Name) {
			return tc.inferBaseReadoutCall(call)
		}
		if isBuiltinPointerAtFn(ident.Name) {
			return tc.inferPointerAtCall(call)
		}
		if ident.Name == "embed" {
			return tc.inferEmbedCall(call)
		}
		if ident.Name == "port_read" || ident.Name == "port_write" {
			return tc.inferPortCall(call, ident.Name)
		}
		if ident.Name == "port_write_bytes" {
			return tc.inferPortWriteBytesCall(call)
		}
		if isBuiltinRandomSeedFn(ident.Name) {
			if len(call.Arguments) != 0 {
				tc.addError(call.GetLocation(), SeverityError,
					"random_seed: expected 0 argument(s), got %d", len(call.Arguments))
			}
			return types.PrimitiveType{Name: types.UInt64}
		}
		if isBuiltinWallClockFn(ident.Name) {
			if len(call.Arguments) != 0 {
				tc.addError(call.GetLocation(), SeverityError,
					"wall_clock_nanos: expected 0 argument(s), got %d", len(call.Arguments))
			}
			return types.PrimitiveType{Name: types.Int64}
		}
		if isBuiltinSetRawModeFn(ident.Name) {
			return tc.inferSetRawModeCall(call)
		}
		if isBuiltinReadKeyFn(ident.Name) {
			return tc.inferReadKeyCall(call)
		}
		if isBuiltinWaitForKeyFn(ident.Name) {
			return tc.inferWaitForKeyCall(call)
		}
		if isBuiltinProgramArgCountFn(ident.Name) {
			if len(call.Arguments) != 0 {
				tc.addError(call.GetLocation(), SeverityError,
					"program_arg_count: expected 0 argument(s), got %d", len(call.Arguments))
			}
			return types.PrimitiveType{Name: types.Int64}
		}
		if isBuiltinProgramArgFn(ident.Name) {
			return tc.inferProgramArgCall(call)
		}
		if isBuiltinTerminalSizeFn(ident.Name) {
			if len(call.Arguments) != 0 {
				tc.addError(call.GetLocation(), SeverityError,
					"terminal_size: expected 0 argument(s), got %d", len(call.Arguments))
			}
			// (columns, rows) — see isBuiltinTerminalSizeFn for why width comes first.
			i64 := types.PrimitiveType{Name: types.Int64}
			return types.TupleType{Elements: []types.Type{i64, i64}}
		}
		// **A float builtin written as a free call**: `sqrt(5.0)`, `pow(2.0, 10.0)`,
		// `floor(2.7)`. The registry is keyed by *receiver* and is reached only from
		// member dispatch, so a bare call found nothing and reported the name undefined —
		// while `sinh(1.0)` from `std.math` worked, because that one is an ordinary
		// declaration and UFCS lets any `self`-first function be called either way. The
		// asymmetry was invisible from the names, which is what makes it worth removing
		// rather than documenting.
		//
		// **Desugared into the method form rather than resolved here**, which is
		// `desugarUFCSCall` run backwards. Everything downstream — the builtin signature,
		// `SetBuiltinMethod`, the purity ladders, `noalloc`, the const-initializer walk and
		// the backend's lowering — already handles a MemberExpr callee and needs to learn
		// nothing. Resolving the free form in place would mean a second copy of all of it,
		// which is the drift hazard rule 8 keeps cataloguing.
		//
		// **Last, after every lookup has missed**, so a declaration of the name still wins:
		// that is the same ordering member dispatch uses, where the builtins are consulted
		// only once a field and a trait method have both missed.
		//
		// No type test on the first argument — the member path owns that question, and
		// answers `sqrt(5)` with `i64 has no method "sqrt"` rather than a second opinion
		// from here.
		if len(call.Arguments) >= 1 && isFloatBuiltinName(ident.Name) {
			desugarBuiltinFreeCall(call, ident)
			return tc.inferFunctionCallExpr(call)
		}
		// A name that exists but belongs privately to another module gets the
		// privacy diagnostic rather than "undefined": the distinction between "no
		// such function" and "not yours to call" is the whole point of the rule. Unless
		// another module exports the name: then the fix is an import (below).
		if v := tc.visibilityOf(ident.Name); v.found && !v.isPublic && !tc.exportedElsewhere(ident.Name, call.GetLocation()) {
			tc.checkVisible(v, call.GetLocation())
			return nil
		}
		// Published for the passes after this one: the call is already refused here, so
		// analysing it is at best redundant and at worst a cascade (see SetUnresolvedCallee).
		tc.typeTable.SetUnresolvedCallee(call)
		tc.addError(call.GetLocation(), SeverityError, "undefined function %q%s", ident.Name, tc.unimportedHint(ident.Name, call.GetLocation()))
		return nil
	}
	// No visibility check on a *successful* lookup: scoping now enforces it
	// structurally. A private declaration lives only in its own module's scope, so a
	// name that resolves is either this module's own or one the global scope holds —
	// and the global scope holds only exports.
	//
	// Checking anyway was actively wrong, because it asked whether *some* declaration
	// of that name is private (via a name-keyed module map that is last-writer-wins)
	// rather than whether *the declaration this reference resolved to* is visible. Two
	// modules each declaring `helper` made one module's call to its own function report
	// the other module's privacy.
	// An overloaded name: several declarations telling themselves apart by the type of
	// their `self` receiver, which at this point is argument 0 whether the call was
	// written `f(m, x)` or desugared from `m.f(x)`.
	if set, ok := sym.(*ast.OverloadSet); ok {
		return tc.inferOverloadedCall(set, call)
	}
	if lambda, ok := sym.(*ast.LambdaExpr); ok {
		callee := tc.bareCalleeFor(ident.Name, lambda, call)
		tc.requireUnsafeCall(ident.Name, callee, call)
		return tc.inferLambdaCall(ident.Name, callee, call)
	}
	// A foreign function is checked against its declared signature like any other call —
	// ExternDeclStmt.Func is the body-less function it is, so nothing below this line
	// knows an extern exists. The scope holds the *declaration* rather than that lambda
	// because a scope entry needs a name and a lambda has none.
	if ext, ok := sym.(*ast.ExternDeclStmt); ok {
		tc.requireUnsafeCall(ident.Name, ext.Func(), call)
		return tc.inferLambdaCall(ident.Name, ext.Func(), call)
	}
	if decl, ok := sym.(*ast.VarDeclStmt); ok {
		lambda, ok := decl.Value.(*ast.LambdaExpr)
		if !ok {
			// Not a literal lambda, but the binding may still hold one: `let add5 =
			// makeAdder(5)` binds a closure returned by a call. Its declared type is
			// then a LambdaType, which carries everything a call site needs, so check
			// against the signature rather than a body that isn't here.
			//
			// A binding with **no initializer** carries its type on the declaration
			// instead: a `for` variable (typed from the iterable, setLoopVarType) and a
			// destructured name (checkDestructuringDecl). Inferring their nil value is
			// what reported `for g in fs { g() }` as a definition cycle.
			var declValType types.Type
			if decl.Value == nil {
				declValType = tc.effectiveType(decl)
			} else {
				declValType = tc.inferExprType(decl.Value)
			}
			if lt, ok := tc.callableSignature(declValType, call.GetLocation()); ok {
				tc.typeTable.Set(ident, lt) // the indirect call's signature (see above)
				return tc.inferLambdaCallFromType(ident.Name, lt, call)
			}
			if declValType == nil {
				// The initializer has no type *yet*. The reachable way to get here is a
				// definition cycle — `let f = f(1)`, or the mutual `let a = b(1); let b
				// = a(1)` — which the guard in inferExprType breaks by returning nil
				// rather than recursing until the process dies. Say that, instead of
				// formatting the nil through `%s` and emitting the Go verb error
				// `identifier "f" is not callable (type %!s(<nil>))`, which is what this
				// line did and which tells the reader nothing about the actual mistake.
				tc.addError(call.GetLocation(), SeverityError,
					"cannot infer the type of %q: its definition depends on itself. Break the cycle, or annotate it",
					ident.Name)
				return nil
			}
			tc.addError(call.GetLocation(), SeverityError, "identifier %q is not callable (type %s)", ident.Name, declValType)
			return nil
		}
		// Record the callee's signature: a *local* binding of a lambda is a closure
		// value, and calling it lowers as an indirect call through this node's type.
		// The signature is built from the declaration alone (lambdaSignature), never
		// by inferring the lambda as an expression — that would re-check a body
		// checkVarDecl has already checked.
		// The callee may not be the one the scope chain found: a `self` function that
		// does not take this receiver gives way to a reachable one that does (see
		// bareCalleeFor). The recorded signature must be the chosen callee's, since an
		// indirect call lowers through it.
		lambda = tc.bareCalleeFor(ident.Name, lambda, call)
		tc.typeTable.Set(ident, tc.lambdaSignature(lambda))
		tc.requireUnsafeCall(ident.Name, lambda, call)
		return tc.inferLambdaCall(ident.Name, lambda, call)
	}
	tc.typeTable.SetUnresolvedCallee(call)
	tc.addError(call.GetLocation(), SeverityError, "cannot resolve function %q", ident.Name)
	return nil
}

// inferPrintCall type-checks a print/println call: exactly one argument of a
// printable type (string, an integer, a float, bool, or rune), result void. An
// untyped numeric literal argument (`print(5)`) is settled to its default width
// (i64/f64) so the backend has a concrete type to format. Unlike an ordinary
// function, print is polymorphic over the printable types — the backend picks
// the formatting per the argument's type — so it isn't expressed as a single
// LambdaType signature.
func (tc *TypeChecker) inferPrintCall(name string, call *ast.FunctionCallExpr) types.Type {
	if len(call.Arguments) != 1 {
		tc.addError(call.GetLocation(), SeverityError,
			"%s: expected 1 argument(s), got %d", name, len(call.Arguments))
		return types.VoidType{}
	}
	arg := call.Arguments[0]
	argType := tc.inferExprType(arg)
	if argType == nil {
		return types.VoidType{}
	}
	// The same rewrite interpolation applies: a type parameter bound by a `show` trait
	// becomes `arg.show()`, which is a string and prints like any other.
	if rewritten, rewrittenType, ok := tc.desugarShowOperand(arg, argType); ok {
		call.Arguments[0] = rewritten
		arg, argType = rewritten, rewrittenType
		if argType == nil {
			return types.VoidType{}
		}
	}
	if !isPrintableType(argType) {
		if g, isVar := argType.(types.GenericType); isVar {
			tc.reportUnshowableTypeParameter(arg, g, "print")
			return types.VoidType{}
		}
		if tc.inShowImplFor(argType) {
			tc.reportShowSelfRecursion(arg, argType, "print")
			return types.VoidType{}
		}
		tc.addError(arg.GetLocation(), SeverityError,
			"%s: cannot print a value of type %s (expected a string, an integer, a float, bool, or rune)",
			name, argType)
		return types.VoidType{}
	}
	// Settle an untyped numeric literal to its default width so the backend reads a
	// concrete type (a non-literal or already-concrete arg is left unchanged).
	if types.IsNumeric(argType) {
		tc.propagateExpectedType(arg, promoteToDefault(argType))
	}
	return types.VoidType{}
}

// inferPanicCall type-checks `panic(msg)`: exactly one `string` argument, and a
// result of `never` (types.NeverType), which is assignable to anything — so the
// call is legal wherever a value of any type is expected, and legal as a statement.
//
// The message is a runtime `string`, not a literal: an interpolated message
// ("index ${i} out of range") is the case that makes a panic worth writing at all,
// and restricting it to a literal would rule that out. The backend's existing traps
// bake a constant message into a cached function; this one passes the fat pointer
// through (see panicMessageFunc).
//
// It returns NeverType even on the error paths below, so one mistake produces one
// diagnostic: handing back nil would make every construct downstream report the
// missing type as a second, less specific error.
func (tc *TypeChecker) inferPanicCall(call *ast.FunctionCallExpr) types.Type {
	if len(call.Arguments) != 1 {
		tc.addError(call.GetLocation(), SeverityError,
			"panic: expected 1 argument(s), got %d", len(call.Arguments))
		return types.NeverType{}
	}
	arg := call.Arguments[0]
	if argType := tc.inferExprType(arg); argType != nil && !types.IsString(argType) {
		tc.addError(arg.GetLocation(), SeverityError,
			"panic: message must be a string, got %s", promoteToDefault(argType))
	}
	return types.NeverType{}
}

// inferReadLineCall type-checks `read_line()` and gives it the type
// `Maybe<string>` — see isBuiltinReadLineFn for why that is the return type.
//
// The `Maybe` is the program's *canonical* one, reached through the kind stamped
// at collection rather than by writing the name "Maybe" here. That matters because
// the canonical type's spelling is deliberately free (the `@builtin(Maybe)` marker
// confers the identity, not the name), so a hard-coded "Maybe" would build a type
// naming whatever the user happens to have declared — which is precisely the type
// the marker says is *not* the canonical one. It also means a program with no
// prelude gets a diagnostic saying what is missing, instead of a
// ParameterizedType pointing at an undeclared name that fails later and further
// away.
func (tc *TypeChecker) inferReadLineCall(call *ast.FunctionCallExpr) types.Type {
	if len(call.Arguments) != 0 {
		tc.addError(call.GetLocation(), SeverityError,
			"read_line: expected 0 argument(s), got %d", len(call.Arguments))
	}
	name, ok := tc.canonicalTypeName("Maybe", call.GetLocation())
	if !ok {
		tc.addError(call.GetLocation(), SeverityError,
			"read_line returns a Maybe, and this program has no canonical Maybe type "+
				"(it is normally the prelude's)")
		return nil
	}
	return types.ParameterizedType{
		Name:          name,
		TypeArguments: []types.Type{types.PrimitiveType{Name: types.String}},
	}
}

// inferDirNamesCall type-checks `dir_names(path)` and gives it the type
// `Maybe<[]string>` — see isBuiltinDirNamesFn for what it answers and why it is a
// builtin at all.
//
// The `Maybe` is the program's *canonical* one, reached through the kind stamped at
// collection rather than by writing the name "Maybe" here, for the reason
// inferReadLineCall states: the canonical type's spelling is free, so a hard-coded name
// would build whatever type the program happens to have declared.
//
// **`None` rather than an empty list when the directory cannot be opened**, on
// `read_file`'s rule and for the same reason: a missing directory and an empty one are
// different answers, and a caller that cannot tell them apart reports neither. An empty
// directory is `Some([])`.
func (tc *TypeChecker) inferDirNamesCall(call *ast.FunctionCallExpr) types.Type {
	maybeOf := func(elem types.Type) types.Type {
		name, ok := tc.canonicalTypeName("Maybe", call.GetLocation())
		if !ok {
			tc.addError(call.GetLocation(), SeverityError,
				"dir_names returns a Maybe, and this program has no canonical Maybe type "+
					"(it is normally the prelude's)")
			return nil
		}
		return types.ParameterizedType{Name: name, TypeArguments: []types.Type{elem}}
	}
	names := types.DynamicArrayType{ElementType: types.PrimitiveType{Name: types.String}}
	if len(call.Arguments) != 1 {
		tc.addError(call.GetLocation(), SeverityError,
			"dir_names: expected 1 argument(s), got %d", len(call.Arguments))
		return maybeOf(names)
	}
	argT := tc.inferExprType(call.Arguments[0])
	if argT != nil && !types.IsString(argT) {
		tc.addError(call.Arguments[0].GetLocation(), SeverityError,
			"dir_names: expected a path (a string), got %s", promoteToDefault(argT))
	}
	return maybeOf(names)
}

// inferSetRawModeCall type-checks `set_raw_mode(on)`, whose result is void.
//
// The argument is checked rather than merely counted, because `set_raw_mode(1)` is the
// obvious slip and an unchecked one would reach the backend as an i64 where an i1 is
// expected.
func (tc *TypeChecker) inferSetRawModeCall(call *ast.FunctionCallExpr) types.Type {
	if len(call.Arguments) != 1 {
		tc.addError(call.GetLocation(), SeverityError,
			"set_raw_mode: expected 1 argument(s), got %d", len(call.Arguments))
		return types.VoidType{}
	}
	argT := tc.inferExprType(call.Arguments[0])
	if argT != nil && !types.IsBoolean(argT) {
		tc.addError(call.Arguments[0].GetLocation(), SeverityError,
			"set_raw_mode: expected a bool, got %s", argT)
	}
	return types.VoidType{}
}

// inferWaitForKeyCall type-checks `wait_for_key_ms(timeout)`, whose result is a bool.
//
// The argument is checked rather than merely counted: a float timeout is the plausible
// slip (`wait_for_key_ms(0.025)` for "25ms"), and unchecked it would reach the backend as
// a double where an i64 is expected.
func (tc *TypeChecker) inferWaitForKeyCall(call *ast.FunctionCallExpr) types.Type {
	if len(call.Arguments) != 1 {
		tc.addError(call.GetLocation(), SeverityError,
			"wait_for_key_ms: expected 1 argument(s), got %d", len(call.Arguments))
		return types.PrimitiveType{Name: types.Boolean}
	}
	argT := tc.inferExprType(call.Arguments[0])
	if argT != nil && !isIntegerOperand(argT) {
		tc.addError(call.Arguments[0].GetLocation(), SeverityError,
			"wait_for_key_ms: expected a timeout in milliseconds (an integer), got %s",
			promoteToDefault(argT))
	}
	tc.propagateExpectedType(call.Arguments[0], types.PrimitiveType{Name: types.Int64})
	return types.PrimitiveType{Name: types.Boolean}
}

// inferProgramArgCall type-checks `program_arg(i)`: one integer index, a `string` back.
func (tc *TypeChecker) inferProgramArgCall(call *ast.FunctionCallExpr) types.Type {
	str := types.PrimitiveType{Name: types.String}
	if len(call.Arguments) != 1 {
		tc.addError(call.GetLocation(), SeverityError,
			"program_arg: expected 1 argument(s), got %d", len(call.Arguments))
		return str
	}
	argT := tc.inferExprType(call.Arguments[0])
	if argT != nil && !isIntegerOperand(argT) {
		tc.addError(call.Arguments[0].GetLocation(), SeverityError,
			"program_arg: expected an index (an integer), got %s", promoteToDefault(argT))
	}
	tc.propagateExpectedType(call.Arguments[0], types.PrimitiveType{Name: types.Int64})
	return str
}

// inferReadKeyCall type-checks `read_key()` and gives it the type `Maybe<rune>`.
//
// The `Maybe` is the program's *canonical* one, reached through the kind stamped at
// collection rather than by writing the name "Maybe" here — the same reasoning as
// inferReadLineCall, and for the same reason: the canonical type's spelling is free, so
// a hard-coded name would build whatever type the program happens to have declared.
func (tc *TypeChecker) inferReadKeyCall(call *ast.FunctionCallExpr) types.Type {
	if len(call.Arguments) != 0 {
		tc.addError(call.GetLocation(), SeverityError,
			"read_key: expected 0 argument(s), got %d", len(call.Arguments))
	}
	name, ok := tc.canonicalTypeName("Maybe", call.GetLocation())
	if !ok {
		tc.addError(call.GetLocation(), SeverityError,
			"read_key returns a Maybe, and this program has no canonical Maybe type "+
				"(it is normally the prelude's)")
		return nil
	}
	return types.ParameterizedType{
		Name:          name,
		TypeArguments: []types.Type{types.PrimitiveType{Name: types.Rune}},
	}
}

// inferDirectLambdaCall type-checks a call where the callee is a bare lambda
// expression, e.g. ((n: int) -> int => n * 2)(5).
func (tc *TypeChecker) inferDirectLambdaCall(lambda *ast.LambdaExpr, call *ast.FunctionCallExpr) types.Type {
	return tc.inferLambdaCall("lambda", lambda, call)
}

// inferMemberCall type-checks a call where the callee is a member expression,
// e.g. obj.method(args). A struct field holding a callable (function) value
// is checked first — same priority as plain (non-call) member access via
// inferMemberExprType — falling back to trait-method dispatch only when no
// such field exists. This can't simply delegate to inferMemberExprType (as it
// did before trait dispatch existed): that function emits a "has no field"
// error itself when the lookup misses, which would be wrong/duplicated for a
// name that turns out to resolve via a trait instead.
func (tc *TypeChecker) inferMemberCall(member *ast.MemberExpr, call *ast.FunctionCallExpr) types.Type {
	if result, handled := tc.inferFixedFromBits(member, call); handled {
		return result
	}
	// `math.double(21)` — a call through an imported namespace resolves to the
	// module's function, then goes through the ordinary call path so arguments and
	// generics are checked exactly as a direct call would be.
	//
	// That means calling inferLambdaCall against the *declaration*, the same entry point
	// inferIdentifierCall uses, rather than checking against the declared signature: a
	// generic callee's type variables are free until this call's arguments solve them, so
	// the signature route rejected every generic namespace call ("cannot assign
	// Maybe<i64> to Maybe<t>") and, when it did not, recorded no instantiation for the
	// backend to emit. A member that is not a function (a type) keeps the type route.
	// A member overloaded on its receiver has no one declaration to hand back: it is
	// chosen by the first argument, as a bare call to the name is (10/02: overloading
	// `collision.mirrored` for a second receiver made `collision.mirrored(s, 8)` "no
	// member" while `s.mirrored(8)` and an imported `mirrored(s, 8)` resolved).
	if set, handled := tc.namespaceOverloads(member); handled {
		if set == nil {
			return nil
		}
		return tc.inferOverloadedCall(set, call)
	}
	if t, fn, handled := tc.moduleMemberType(member); handled {
		if fn != nil {
			return tc.inferLambdaCall(member.Property.Name, fn, call)
		}
		if lt, ok := tc.callableSignature(t, call.GetLocation()); ok {
			return tc.inferLambdaCallFromType(member.Property.Name, lt, call)
		}
		return nil
	}
	// **The receiver is not the call's value**, so the call's context does not reach it —
	// behind a barrier, as a statement in a branch is (withoutExpectedType). In a chain
	// `m.flat_map(f).flat_map(g)` under `-> Maybe<string>`, the inner call solved its own
	// result from the outer's context and refused `f` returning `Maybe<i64>` (10/13, Vega's
	// `mcp_checks.image_png`); split at a `let`, the same chain was typed.
	//
	// **Except through a method whose result is its receiver** (10/21): every declaration
	// of the name this file can reach returns the type its `self` takes — a builder's
	// `node.with_class("x")` — so the receiver *is* the call's value, as far as its type
	// goes, and the context is the receiver's too. Without it a leaf builder whose type
	// variable no argument reaches (`text<e>("Title")`, a `Node<e>`) could not be chained
	// at all: `text("Title").with_class("t")` in a `Node<Msg>` view was "cannot infer e".
	//
	// **And through one whose return settles its receiver** (10/27): `[…].flatten()` as a
	// `[]Node<Ev>` takes `[][]Node<Ev>` to its receiver — see receiverContext.
	if ret, handled := tc.callThroughTypeName(member, call); handled {
		return ret
	}
	var objType types.Type
	var recvWant types.Type
	if want := tc.currentExpectedType(); want != nil {
		recvWant = tc.receiverContext(member.Property.Name, member.GetLocation(), want)
	}
	if recvWant != nil {
		restore := tc.pushExpectedType(recvWant, member.Object.GetLocation())
		objType = tc.inferExprType(member.Object)
		restore()
	} else {
		tc.withoutExpectedType(func() { objType = tc.inferExprType(member.Object) })
	}
	if objType == nil {
		// The receiver has been refused already, so no method was found and none will be:
		// the call charges nothing (SetUnresolvedCallee). Charged every effect instead, a
		// type error in `(x * f64(n)).floor()` with `x: f32` was reported first as "pure
		// function calls impure function floor", and again at every pure caller (11/11).
		tc.typeTable.SetUnresolvedCallee(call)
		return nil
	}
	objType = tc.resolveType(objType, member.Object.GetLocation())

	// **An untyped literal receiver is pinned to its default width here**, before any of
	// the three resolution paths below, because all three need a concrete type and only
	// one of them used to promote.
	//
	// `builtinMethodSignature` promotes internally, so `1.5.floor()` has worked since
	// literals became postfix heads (08/06) — but trait dispatch and UFCS run *first* and
	// saw `untyped_float`, which matches no impl and no `self: f64` parameter. So every
	// prelude function over a float was unreachable from the literal a reader would
	// naturally try it on: `(2.5).abs()` and `(1.0 / 3.0).to_fixed(4)` both reported
	// *"float literal has no method"* while the identical call on a `let`-bound `f64`
	// worked. That is the same gap the 08/06 grammar change closed one layer up, left
	// open in the layer below it.
	//
	// The node is pinned too, not just the local: the backend reads the receiver's
	// recorded type, and a literal left untyped there fails to lower.
	//
	// **But not yet, and that is the whole of the second fix here.** Pinning the *node*
	// settles the receiver before the call is solved, so a callee generic in its own
	// receiver had its variable bound by the literal's default rather than by the call:
	// `200.min(w)` on a `u8` reported *"cannot infer type variable t from these
	// arguments"* about a call that determines it perfectly well, while `w.min(200)`
	// worked — one call whose two spellings disagreed, in the prelude's own `min`/`max`.
	// So the promotion is applied to the local, which is what every rung *matches*
	// against, and `pinReceiver` writes it to the node only where the rung taken needs a
	// settled type. The UFCS rung defers instead, and the receiver — argument 0 by then —
	// adopts what the call binds, on exactly the rule an untyped literal *argument*
	// already followed since 08/22.
	pinReceiver := func() {}
	if p, ok := objType.(types.PrimitiveType); ok {
		switch p.Name {
		case types.UntypedInt, types.UntypedSignedInt, types.UntypedFloat:
			objType = promoteToDefault(objType)
			promoted := objType
			pinReceiver = func() { tc.typeTable.Set(member.Object, promoted) }
		}
	}
	methodName := member.Property.Name

	// A struct field holding a lambda is looked up on the (generic-substituted)
	// struct; trait dispatch below keeps the original objType, which for a
	// generic receiver is the ParameterizedType still carrying the type
	// arguments the unifier needs.
	if f, ok := structFieldByName(tc.resolveGenericAggregate(objType, member.Object.GetLocation()), methodName); ok {
		pinReceiver()
		// The member node keeps the field's declared type, wrapper and all — the
		// call goes through the stripped signature, but the *value* the member
		// denotes is still the newtype (reading it out elsewhere is E047's business).
		tc.typeTable.Set(member, f.Type)
		if lambdaType, ok := tc.callableSignature(f.Type, call.GetLocation()); ok {
			return tc.inferLambdaCallFromType(methodName, lambdaType, call)
		}
		tc.addError(call.GetLocation(), SeverityError,
			"member %q is not callable (type %s)", methodName, f.Type)
		return nil
	}

	if matches := tc.resolveTraitMethod(objType, methodName, ""); len(matches) > 0 {
		if len(matches) > 1 {
			tc.reportAmbiguousTraitCall(methodName, matches, call.GetLocation())
			return nil
		}
		pinReceiver()
		return tc.inferResolvedTraitMethodCall(methodName, matches[0], call, member.Object)
	}

	// The receiver's type may be a bare type parameter (`self.value` of type `t`
	// inside a generic impl body). It has no concrete impl, but a `where t: Trait`
	// bound in scope lets a method the bound's trait declares be dispatched
	// against that trait's signature (Self = the parameter).
	// Inside a default body an applied `Self<a>` receiver is the trait's own abstract
	// variable at arguments; it dispatches through Self's bound like the bare `Self`,
	// the arguments seeding the method's own variables (solveBoundMethodTypeVars).
	if st, ok := objType.(types.SelfType); ok && len(st.Args) > 0 && tc.currentDefaultTrait != "" {
		objType = types.GenericType{Name: selfVar}
	}
	if g, ok := objType.(types.GenericType); ok {
		if ret, ok := tc.dispatchViaGenericBound(g, methodName, call, member.Object); ok {
			return ret
		}
		// A **free function with a generic receiver** is the other thing `t` can have a
		// method from, and it is the rung the ladder was missing: `a.max(b)` inside
		// `where t: Ord` resolves to the prelude's `max(self: t, other: t)` exactly as
		// `max(a, b)` already did. Written method-style it used to report *"type
		// parameter t has no method max; add a `where t: Trait` bound"* — advice naming
		// a bound the author had already written — so the two spellings of one call
		// disagreed, in the code the prelude's own `self` receivers exist to encourage.
		//
		// Below the bound, so a trait method the receiver genuinely declares still wins,
		// and above the errors rather than after them, since a candidate matching means
		// there was nothing wrong to report. `receiverAccepts` is what keeps it honest:
		// a concrete `self: string` does not unify with a type variable, so only a
		// candidate generic in its own receiver is reachable here.
		if ret, handled := tc.callViaUFCS(objType, methodName, member, call, pinReceiver); handled {
			return ret
		}
		// Inside a trait's default body the receiver is `Self`, which is a type variable
		// by construction and not one the author wrote — so the generic advice names a
		// `where Self: Trait` clause that no program can write. The question there is
		// which trait declares the method, and the answer is the one being declared.
		if g.Name == selfVar && tc.currentDefaultTrait != "" {
			tc.addError(member.GetLocation(), SeverityError,
				"trait %s does not declare a method %q, so a default body cannot call it on `self`; declare it in %s (or in a supertrait) first",
				tc.currentDefaultTrait, methodName, tc.currentDefaultTrait)
			return nil
		}
		tc.addError(member.GetLocation(), SeverityError,
			"type parameter %s has no method %q; add a `where %s: Trait` bound whose trait declares it",
			g.Name, methodName, g.Name)
		return nil
	}

	// UFCS: a free function that opted in by naming its first parameter `self`
	// (typechecker_ufcs.go). Below a real trait impl, so an impl always wins; above
	// the builtins, so a `self` function may shadow one — matching the rule that user
	// code beats a compiler-provided method. The call is rewritten to pass the
	// receiver as its first argument and then checked as the direct call it now is.
	//
	// Against the *declaration*, not a signature — the same reason the namespace path
	// at the top of this function gives: a generic callee's type variables are free
	// until this call's arguments solve them, and solving is also what records the
	// specialization the backend emits. With the receiver prepended, a `Maybe<i64>`
	// receiver binds `t` exactly as it does when the call is written `map(m, f)`.
	if ret, handled := tc.callViaUFCS(objType, methodName, member, call, pinReceiver); handled {
		return ret
	}

	// A compiler-provided method on a primitive receiver (e.g. `x.wrapping_add(y)`
	// on an integer). Checked last so a user type or trait impl of the same name
	// always takes priority (see builtins.go).
	sig, ok := tc.narrowingSignature(objType, methodName, call, member)
	if ok && sig == nil {
		return nil
	}
	if !ok {
		sig, ok = tc.builtinMethodSignature(objType, methodName, member.GetLocation())
	}
	if ok {
		// Pinned to its default width, which is what this rung has always needed:
		// `1.wrapping_add(2)` is i64 arithmetic and `(1.5).floor()` is f64's. The
		// promotion itself used to happen *here*, which is why only this path could see
		// through an untyped literal at all; it now happens above, for every rung, and
		// only the write to the node is still this rung's to make.
		pinReceiver()
		tc.typeTable.Set(member, sig)
		// Publish the resolution: a later pass sees only a MemberExpr callee, and the
		// dotted name it can derive from that (`x.wrapping_mul`) names nothing in any
		// table — so without this the purity pass charges the unresolved-callee default
		// (AllEffects) and every builtin method becomes unusable from `pure`/`det`/
		// `noalloc` code. See MethodTable.SetBuiltinMethod.
		// Whether it allocates travels with the resolution, because only here is the
		// receiver's type still in hand: `slice` is a string method and nothing else,
		// but a consumer testing the bare name would have to take that on faith.
		tc.methodTable.SetBuiltinMethod(call, builtinMethodAllocates(objType, methodName),
			builtinMethodMutates(objType, methodName))
		tc.checkBuiltinMutatesReceiver(objType, methodName, member)
		tc.requireUnsafeBuiltin(objType, methodName, member)
		tc.checkSliceBounds(methodName, call)
		return tc.inferLambdaCallFromType(methodName, sig, call)
	}

	// A `newtype` is transparent to its base's methods: `type Name = string`
	// supports `len()`, `slice()` and `trim()`, because a Name **is** a string at run
	// time and the isolation newtype buys is about assignment, not about losing every
	// operation the base has. Without this a wrapped string is a string you cannot do
	// anything with, which is not a trade anyone would take.
	//
	// Tried *after* everything above rather than by stripping at the top, so a method
	// written for the newtype itself still wins over the base's — the same
	// user-code-beats-builtin ordering the rungs above follow.
	//
	// The receiver occurrence is re-recorded at the base type, exactly as the untyped
	// literal promotion below does and for the same reason: the argument check that
	// follows compares the recorded type against a `self: string` parameter, and the
	// backend reads the node too (its `recordedType` already strips newtypes, so this
	// only agrees with what lowering was going to do anyway). It is this *occurrence*
	// of the receiver, not the binding, so the variable keeps its newtype elsewhere.
	// Resolved as it strips: a *generic* newtype's base is a ParameterizedType that has to
	// be resolved before the wrapper underneath it is visible, so `type Outer<t> =
	// Inner<t>` over `type Inner<t> = []t` stopped one layer short and `o.len()` reported
	// "member access on non-struct type Outer".
	if base := tc.stripNewtypeResolving(objType, member.Object.GetLocation()); base != nil {
		if _, isNewtype := objType.(*types.ConstrainedType); isNewtype {
			if fn, res := tc.ufcsCandidate(base, methodName, member, call); res != ufcsNoMatch {
				if res == ufcsRefused {
					return nil
				}
				tc.typeTable.Set(member.Object, base)
				tc.desugarUFCSCall(member, call, fn)
				tc.requireUnsafeCall(methodName, fn, call)
				return tc.inferLambdaCall(methodName, fn, call)
			}
			sig, ok := tc.narrowingSignature(base, methodName, call, member)
			if ok && sig == nil {
				return nil
			}
			if !ok {
				sig, ok = tc.builtinMethodSignature(base, methodName, member.GetLocation())
			}
			if ok {
				// The overflow-arithmetic family stops at the wrapper (lyra-E043).
				// Arithmetic on a newtype is opt-in — `Cents + Cents` is refused until
				// the type has an operator impl — and `wrapping_*`/`saturating_*`/
				// `checked_*` are those operators' escape hatches, so reaching them
				// through the fallback handed out exactly the arithmetic the operator
				// rule withholds. Worse than an inconsistency: the base-typed parameter
				// accepted a *mixed* operand (`cents.wrapping_add(plain_i64)`), the
				// silent unit-mixup a newtype exists to prevent, while the checked `+`
				// refused even two Cents. The message names both explicit paths through;
				// see CodeNewtypeArithmeticOptIn for why "make the argument match the
				// newtype" was not one of them.
				if isOverflowArithBuiltin(methodName) {
					tc.addErrorCode(member.GetLocation(), SeverityError, diag.CodeNewtypeArithmeticOptIn,
						"arithmetic on a `type` is opt-in: %s is nominal over %s, so %q does not reach through the wrapper — give %s an operator impl, or convert to its base (`%s(...)`) and operate there",
						objType, base, methodName, objType, base)
					return nil
				}
				tc.typeTable.Set(member.Object, base)
				tc.typeTable.Set(member, sig)
				tc.methodTable.SetBuiltinMethod(call, builtinMethodAllocates(base, methodName),
					builtinMethodMutates(base, methodName))
				// A newtype is transparent to its base's methods, so it is transparent to
				// their argument rules too — `type Name = string` slices exactly as a
				// string does, and a negative bound is as wrong through the wrapper.
				tc.checkSliceBounds(methodName, call)
				return tc.inferLambdaCallFromType(methodName, sig, call)
			}
		}
	}

	// A free function of this name that *nearly* matched — one that never opted in, or
	// one this file has not imported — is the likeliest thing the author meant, so the
	// "no such member" message says so rather than leaving them hunting for a method.
	hint := tc.ufcsHint(methodName, objType, member.GetLocation())
	switch t := objType.(type) {
	case types.NamedStructType:
		tc.addError(member.GetLocation(), SeverityError, "%s has no field or method %q%s", t.Name, methodName, hint)
	case types.AnonymousStructType:
		tc.addError(member.GetLocation(), SeverityError, "anonymous struct has no field %q%s", methodName, hint)
	case types.PrimitiveType:
		// A primitive is a valid method receiver (see the builtin methods above),
		// so report the missing method rather than "non-struct type".
		tc.addError(member.GetLocation(), SeverityError, "%s has no method %q%s", t, methodName, hint)
	default:
		// A method call on anything else — an array, a `Maybe`, a tuple — is a missing method
		// too. It said "member access on non-struct type []u8", which reads as though arrays
		// had no methods at all, for `xs.data()` written without `import std.ffi` (11/11).
		if objType != nil {
			if hint == "" {
				hint = tc.maybeReceiverHint(objType, member.GetLocation())
			}
			tc.addError(member.GetLocation(), SeverityError, "%s has no method %q%s", types.Source(promoteToDefault(objType)), methodName, hint)
		}
	}
	return nil
}

// checkMutArgument verifies that an argument passed to a `mut` parameter can
// actually be mutated by the callee.
//
// A `mut` parameter is a *mutable borrow* — the callee writes through to the
// caller's own storage (the backend passes it by reference) — so the argument must
// be two things:
//
//   - an **lvalue**: a binding, or a field/element path rooted at one. A temporary
//     (`f(Point { x: 1 })`, `f(make())`, a literal) has no storage the caller can
//     observe afterwards, so mutating it is meaningless; before this check such a
//     call compiled and silently discarded the writes.
//   - rooted at a **mutable** binding, by the same rule that governs writing to it
//     directly (rootBindingIsMutable). Passing a deeply-immutable `let` to a `mut`
//     parameter was accepted and then mutated it, which is the mutability system
//     being bypassed by a function call.
//
// A copied scalar is no exception (09/27): a `mut` scalar is by reference like any
// other (types.IsByRefParam), so `checkbox("x", true)` has nowhere to write.
func (tc *TypeChecker) checkMutArgument(calleeName string, position int, paramName string, arg ast.Expression, paramType types.Type) {
	tc.lend(arg, calleeName, true)
	tc.typeTable.MarkMutArgument(arg)
	if m, decl, ok := tc.namespacedPlace(arg); ok {
		if !decl.CanMutateInterior() {
			tc.addError(arg.GetLocation(), SeverityError,
				"%s: argument %d (%s): cannot pass immutable binding %q to a `mut` parameter (declare it `var`, or take the parameter by value)",
				calleeName, position, paramName, namespacedName(m))
		}
		return
	}
	root := rootIdentifier(arg)
	if root == nil {
		tc.addError(arg.GetLocation(), SeverityError,
			"%s: argument %d (%s): a `mut` parameter mutates the caller's value, so the argument must be a variable or a field/element of one, not a temporary",
			calleeName, position, paramName)
		return
	}
	if !tc.rootBindingIsMutable(root) {
		tc.addError(arg.GetLocation(), SeverityError,
			"%s: argument %d (%s): cannot pass immutable binding %q to a `mut` parameter (declare it `var`, or take the parameter by value)",
			calleeName, position, paramName, root.Name)
	}
}

// checkExclusiveMutableBorrow rejects passing overlapping storage to a `mut`
// parameter and to any other by-reference parameter of the same call.
//
// `mut` and `ref` are both lowered as pointers to the caller's storage, so two
// arguments reaching the same storage are two views of the same memory. If either is
// `mut`, the callee's writes are visible through the other view mid-call, and
// which value it observes depends on statement order inside a function the caller
// can't see. `both(p, p)` with `(a: ref Pt, b: mut Pt)` reads 1 or 99 purely by
// where `a.x` sits relative to `b.x = 99`, and `two(p, p)` with two `mut`
// parameters lets each write clobber the other's.
//
// The rule is Rust's: a mutable borrow is *exclusive*. Enforcing it here is what
// keeps by-reference lowering from being observable — a `ref` may see the caller's
// live value rather than a snapshot only when nothing can mutate it during the
// call. Lyra has no general borrow checker, so this is deliberately narrow: it
// compares the arguments' *places* within one call, which is exactly the aliasing that
// by-reference parameter passing introduces. Two `ref` arguments reaching one place
// are fine — neither can write.
//
// **Places, not roots** (09/25). Two arguments conflict when one's path is a prefix of
// the other's — `s` and `s.a`, or `s.a` twice — and not when they part at a field:
// `s.music` and `s.chip` are two slots, as disjoint as two variables, which is what
// Rust's disjoint-field borrows admit too. It compared roots until then, so
// `play(s.music, s.chip)` was refused and a program had to split one struct into two
// variables to make the call. Two steps cannot be told apart statically and stay
// conservative (see placeOverlaps): an element `xs[i]` against `xs[j]`, since `i` may
// equal `j`, and a union's members, which all live at offset 0.
//
// This is about the *slots* a by-reference argument points into. Two fields holding
// the same reference-counted array still share its buffer — as two variables holding
// it already could — which is the separate observable-aliasing question (todo.md,
// borrow model (e)), not something this check ever covered.
//
// A `ref` scalar is exempt for the same reason it is passed by value
// (types.IsByRefParam): there is no shared storage to alias. A `mut` scalar is not —
// `swap(a, a)` hands the callee one slot twice.
//
// A bare argument holding a managed value is a value, not a view, and stays out of it: the
// ownership pass holds one beside a `mut` (holdBareBesideMut), so `f(ys, ys)` with `(xs: []T,
// m: mut []T)` reads the array as it was when `m = [...]` replaces it.
func (tc *TypeChecker) checkExclusiveMutableBorrow(calleeName string, lambda *ast.LambdaExpr, call *ast.FunctionCallExpr) {
	type argPlace struct {
		place    place
		position int
		isMut    bool
	}
	var places []argPlace
	for i, arg := range call.Arguments {
		if i >= len(lambda.Parameters) {
			break
		}
		param := lambda.Parameters[i]
		if param.Type == nil {
			continue
		}
		mode := param.TypeModifier
		if !types.IsByRefParam(mode, tc.resolveType(param.Type, param.GetLocation())) {
			continue // `own` transfers a copy; a bare parameter or a `ref` scalar is a value
		}
		tc.lend(arg, calleeName, mode == types.Mut)
		p, ok := tc.placeOf(arg)
		if !ok {
			continue // a temporary has no storage to alias
		}
		places = append(places, argPlace{place: p, position: i + 1, isMut: mode == types.Mut})
	}
	for i, a := range places {
		for _, b := range places[i+1:] {
			if !a.isMut && !b.isMut {
				continue
			}
			overlap, uncertain := placeOverlaps(a.place, b.place)
			if !overlap {
				continue
			}
			mut, other := a, b
			if !a.isMut {
				mut, other = b, a
			}
			if uncertain {
				tc.addError(call.GetLocation(), SeverityError,
					"%s: argument %d (%q) is `mut`, and argument %d (%q) may be the same storage — an element's index is only known when the program runs, and a union's members share one slot; a `mut` borrow is exclusive, so pass one of them, or copy the other into a variable first",
					calleeName, mut.position, mut.place.String(), other.position, other.place.String())
			} else if mut.place.String() == other.place.String() {
				tc.addError(call.GetLocation(), SeverityError,
					"%s: %q is passed to argument %d as `mut` and also to argument %d — a `mut` borrow is exclusive, so no other argument of the same call may name it",
					calleeName, mut.place.String(), mut.position, other.position)
			} else {
				tc.addError(call.GetLocation(), SeverityError,
					"%s: argument %d (%q) is `mut`, and argument %d (%q) overlaps it — a `mut` borrow is exclusive, so no other argument of the same call may reach the same storage",
					calleeName, mut.position, mut.place.String(), other.position, other.place.String())
			}
			return
		}
	}
}

// place is an argument's storage path: the binding it is rooted at, then one step per
// field, tuple position or element on the way in (ast.PlaceObject's steps).
type place struct {
	root  string
	steps []placeStep
}

// placeStep is one step of a place. A `wildcard` step may be any slot — an element, whose
// index is a runtime value, or a union member, which shares storage with its siblings.
type placeStep struct {
	name     string
	wildcard bool
}

func (p place) String() string {
	var b strings.Builder
	b.WriteString(p.root)
	for _, s := range p.steps {
		if s.name == "[]" {
			b.WriteString("[…]")
		} else {
			b.WriteString(".")
			b.WriteString(s.name)
		}
	}
	return b.String()
}

// placeOf is the place an argument names, and false for anything that is not a path
// from a binding — a temporary, or a deref, which ends a path at storage a pointer names.
func (tc *TypeChecker) placeOf(expr ast.Expression) (place, bool) {
	var reversed []placeStep
	rooted := func(root string) place {
		steps := make([]placeStep, len(reversed))
		for i, s := range reversed {
			steps[len(reversed)-1-i] = s
		}
		return place{root: root, steps: steps}
	}
	for {
		switch e := expr.(type) {
		case *ast.IdentifierExpr:
			return rooted(e.Name), true
		case *ast.MemberExpr:
			// `lib.queue`: another module's binding is the root, spelt as written.
			if _, ok := tc.namespacedBinding(e); ok {
				return rooted(namespacedName(e)), true
			}
			_, isUnion := tc.placeObjectType(e.Object).(types.UnionType)
			reversed = append(reversed, placeStep{name: e.Property.Name, wildcard: isUnion})
		case *ast.TupleIndexExpr:
			reversed = append(reversed, placeStep{name: strconv.Itoa(e.Index)})
		case *ast.IndexExpr:
			reversed = append(reversed, placeStep{name: "[]", wildcard: true})
		}
		object, ok := ast.PlaceObject(expr)
		if !ok {
			return place{}, false
		}
		expr = object
	}
}

// placeObjectType is the type of a place's object, for telling a union's member from a
// field. Inferred while checking; once a statement is checked (the lyra-W032 sweep) the
// scope it was checked in is gone, so only what was recorded is read — inferring then
// would report `self` and a desugared temporary as undefined.
func (tc *TypeChecker) placeObjectType(object ast.Expression) types.Type {
	var t types.Type
	if tc.sweepingChecked {
		t, _ = tc.typeTable.Get(object)
	} else {
		t = tc.inferExprType(object)
	}
	if t == nil {
		return nil
	}
	return tc.stripNewtypeResolving(tc.resolveType(t, object.GetLocation()), object.GetLocation())
}

// placeOverlaps reports whether two places may share storage: the same root, and one
// path a prefix of the other where a wildcard step matches any step. Parting at two
// different named steps is what makes them disjoint. `uncertain` says the overlap rests
// on a wildcard — two elements, or two union members — rather than on one place
// containing the other, which the diagnostic words differently.
func placeOverlaps(a, b place) (overlap, uncertain bool) {
	if a.root != b.root {
		return false, false
	}
	for i := 0; i < len(a.steps) && i < len(b.steps); i++ {
		sa, sb := a.steps[i], b.steps[i]
		if sa.wildcard || sb.wildcard {
			uncertain = true
			continue
		}
		if sa.name != sb.name {
			return false, false
		}
	}
	return true, uncertain
}

// checkReturnStmt checks a `return` that is **not** one of the body block's own
// statements — one nested inside an `if`, a loop, or a match arm.
//
// checkBlockReturn handles only the returns it can see in `block.Statements`; a
// nested one arrives here through checkNode, and until 08/08 nothing handled it at
// all. Its value was therefore never checked against the declared return type and,
// more consequentially, never given that type as *context* — so a data constructor in
// an early return had no expected type to instantiate against, and the backend failed
// with `no type recorded for data constructor "None"` (or `for tuple literal`, for
// `Some(v)`) on a program the front end had checked clean. Rule 5 inverted.
//
// **Scalars hid it**, which is why a guard clause looked like it worked: `return 7`
// lowers from the literal's own intrinsic type, needing no context at all. Only a
// value whose type is *decided* by its context — a constructor of a generic type —
// notices that the context never arrived. The idiom this blocked is the ordinary one:
// a guard clause returning `None`, which is how the prelude's own `index` wanted to be
// written and is why `parse_i64` had been written as one long tail if/else instead.
//
// It goes through checkReturnValue like every other return position, so a nested
// return gets the same assignability check, literal-width propagation and allocation
// stamping the top-level ones have always had — the single definition that function's
// doc comment exists to preserve.
func (tc *TypeChecker) checkReturnStmt(s *ast.ReturnStmt) {
	if s == nil {
		return
	}
	if s.Value == nil {
		if tc.enclosingRet != nil {
			tc.checkBareReturn(tc.enclosingFuncName, s, tc.resolveTypeIfKnown(tc.enclosingRet.Type, s.GetLocation()))
		}
		return
	}
	if tc.enclosingRet == nil {
		// A `return` outside any function, already reported by
		// checker.CheckReturnOutsideFunction. Infer anyway so the value's own type is
		// recorded and later passes see a typed expression rather than a hole.
		tc.inferExprType(s.Value)
		return
	}
	// Resolved at use, because enclosingRet stores the return type **as written** —
	// both set sites fill it before their own resolution runs. Every other return
	// position checks against a resolved type, and the drift showed exactly where the
	// twin paths differ: `-> Maybe<(Idx, Len)>` for `alias Idx = i64` accepted a tail
	// `Some((n, 1))` and rejected the same value from a nested return, "expected
	// Maybe<AnonymousTuple(Idx, Len)>, got Maybe<AnonymousTuple(i64, i64)>". The quiet
	// twin, since an unknown name in the annotation was already reported by the
	// signature pass and must not be reported twice.
	declared := tc.resolveTypeIfKnown(tc.enclosingRet.Type, s.GetLocation())
	tc.checkReturnValue(tc.enclosingFuncName, s.Value, s.GetLocation(), declared)
}

// checkBareReturn refuses a `return` with no value in a function that returns one: it
// left the function with nothing where its caller reads a value. Until 11/11 it was
// accepted, and what the caller read was whatever the return slot held — Vega's
// `run_command`, returning `(Studio, []Work)`, handed back a freed studio from an arm
// written `if same { return }` (a use-after-free ASan found). A void function, one whose
// return type is inferred, and a generator (`-> Seq<t>`, which a bare `return` ends) take
// one; `never` takes none, but that is the divergence checks', not this.
func (tc *TypeChecker) checkBareReturn(funcName string, s *ast.ReturnStmt, declared types.Type) {
	if declared == nil || isVoidType(declared) {
		return
	}
	if _, isSeq := seqElementType(declared); isSeq {
		return
	}
	if p, ok := declared.(types.PrimitiveType); ok && p.Name == "never" {
		return
	}
	tc.addError(s.GetLocation(), SeverityError,
		"%s: a `return` with no value in a function returning %s; return one (`return …`)",
		funcName, types.Source(declared))
}

// checkBuiltinMutatesReceiver enforces the mutability rule for a builtin method that
// writes through its receiver — `xs.push(v)`, `bytes.push_utf8(s)`, `xs.push_from(p, n)`,
// `xs.clear()` and `xs.reserve(n)` today.
//
// It asks rootBindingIsMutable, the same predicate `xs[i] = v` goes through, because
// push *is* interior mutation with a different spelling: a plain `let` is deeply
// immutable, and the two forms disagreeing about that would be a hole the reader could
// not see. The message is the assignment one for the same reason — the rule is one rule.
//
// Only an identifier-rooted receiver is checked. A push onto a temporary
// (`f().push(1)`) mutates something with no binding to be immutable, which is useless
// rather than unsound, and there is no name to report against.
func (tc *TypeChecker) checkBuiltinMutatesReceiver(recv types.Type, name string, member *ast.MemberExpr) {
	mutates := false
	switch name {
	case "push", "push_utf8", "push_from", "clear", "reserve", "truncate", "pop":
		_, mutates = recv.(types.DynamicArrayType)
	case "next":
		_, mutates = seqElementType(recv) // a step moves the sequence's cursor
	}
	if !mutates {
		return
	}
	if m, decl, ok := tc.namespacedPlace(member.Object); ok {
		if !decl.CanMutateInterior() {
			tc.addInteriorImmutableError(m.GetLocation(), namespacedName(m), decl.BindingKind)
		}
		return
	}
	root := rootIdentifier(member.Object)
	if root == nil || tc.rootBindingIsMutable(root) {
		return
	}
	if root.IsConst {
		tc.addImmutableBindingError(root.GetLocation(), root.Name, ast.BindingConst)
		return
	}
	if mod, ok := tc.paramMods[root.Name]; ok && tc.paramAt(root.Name, root.GetLocation()) {
		tc.addParamImmutableError(root.GetLocation(), root.Name, mod)
		return
	}
	if sym, ok := tc.lookupAt(root.Name, root.GetLocation()); ok {
		if decl, ok := sym.(*ast.VarDeclStmt); ok {
			tc.addInteriorImmutableError(root.GetLocation(), root.Name, decl.BindingKind)
		}
	}
}

// requireUnsafeCall reports calling an `unsafe` function from a safe context (lyra-E011).
//
// **Here rather than in the syntactic pass that owns the rest of E011**, because this is
// the only question in that policy that needs a *resolved* callee. That pass could match
// the callee's name against the set of top-level unsafe functions, and a name does not
// identify a declaration (hazard 9): an `extern f` made every `f(…)` in the prelude report
// as an unsafe call, `f` there being a callback parameter shadowing nothing at all.
//
// Unsafe-ness is not transitive — a safe function may call an unsafe one from inside an
// `unsafe` block — so this asks only about the context the call sits in.
// requireUnsafeBuiltin reports a builtin method that needs an `unsafe` context.
//
// Only pointer arithmetic is in that set, and it is here rather than in the syntactic pass
// that owns the rest of lyra-E011 for the same reason the unsafe-call half moved: the
// question needs the **receiver's type**, which only inference has. `p.offset(n)` and
// `xs.offset(n)` are the same three tokens, and a name-keyed check would either refuse
// both or neither.
func (tc *TypeChecker) requireUnsafeBuiltin(recv types.Type, name string, member *ast.MemberExpr) {
	// A volatile write needs `^mut`, as `p^ = v` does — checked here, beside the other
	// pointer-builtin rule, because both call sites of a builtin method run this.
	if ptr, isPtr := recv.(types.RawPointerType); isPtr && name == "write_volatile" && !ptr.IsMut {
		tc.addErrorCode(member.GetLocation(), SeverityError, diag.CodeImmutablePointerWrite,
			"`write_volatile` writes through %s, which is read-only; it needs a `^mut` pointer", ptr)
	}
	// A volatile access is to a scalar — a register is one — so nothing read or written
	// that way owns a reference the access would have to retain or release.
	if ptr, isPtr := recv.(types.RawPointerType); isPtr && (name == "read_volatile" || name == "write_volatile") {
		pointee := types.StripNewtype(tc.resolveTypeIfKnown(ptr.Pointee, member.GetLocation()))
		_, isPrim := pointee.(types.PrimitiveType)
		_, isPtrPointee := pointee.(types.RawPointerType)
		if !isPrim && !isPtrPointee || types.IsString(pointee) {
			tc.addError(member.GetLocation(), SeverityError,
				"`%s` reads or writes a number, a bool or a pointer; %s points at %s", name, ptr, ptr.Pointee)
		}
	}
	// `push_from` copies elements as bytes from memory C laid out, so the element must have a
	// C layout: one owning a reference would be duplicated without a retain and freed twice,
	// and a `bool`'s one bit is not the byte C wrote. A type variable is refused for the
	// first reason — nothing says what it will be.
	if dyn, isDyn := recv.(types.DynamicArrayType); isDyn && name == "push_from" {
		elem := tc.resolveTypeIfKnown(dyn.ElementType, member.GetLocation())
		if !tc.hasCLayout(elem, member.GetLocation(), map[string]bool{}) {
			tc.addErrorCode(member.GetLocation(), SeverityError, diag.CodeNotFFISafe,
				"`push_from` copies elements as raw bytes from C memory, so the element type "+
					"needs a C layout — a number, a rune, a pointer, or a struct, tuple or fixed "+
					"array of those; %s has none", dyn.ElementType)
		}
	}
	if tc.inUnsafe {
		return
	}
	switch name {
	case "push_from":
		if _, isDyn := recv.(types.DynamicArrayType); !isDyn {
			return
		}
		// Reading `n` elements through a raw pointer: as `decode_utf8`, nothing can check that
		// they are readable.
		tc.addErrorCode(member.GetLocation(), SeverityError, diag.CodeUnsafeOutsideUnsafe,
			"`push_from` reads through a raw pointer, so it requires an `unsafe` block or function")
	case "offset":
		if _, isPtr := recv.(types.RawPointerType); !isPtr {
			return
		}
		tc.addErrorCode(member.GetLocation(), SeverityError, diag.CodeUnsafeOutsideUnsafe,
			"pointer arithmetic with `offset` requires an `unsafe` block or function")
	case "read_volatile", "write_volatile":
		if _, isPtr := recv.(types.RawPointerType); !isPtr {
			return
		}
		tc.addErrorCode(member.GetLocation(), SeverityError, diag.CodeUnsafeOutsideUnsafe,
			"`%s` reads or writes through a raw pointer, so it requires an `unsafe` block or function", name)
	case "decode_utf8":
		if _, isPtr := recv.(types.RawPointerType); !isPtr {
			return
		}
		// Reading `byte_len` bytes through a raw pointer: nothing here can check that they
		// are readable, and a wrong length reads whatever follows.
		tc.addErrorCode(member.GetLocation(), SeverityError, diag.CodeUnsafeOutsideUnsafe,
			"`decode_utf8` on a raw pointer reads through it, so it requires an `unsafe` block or function")
	case "cstring_ptr":
		if !types.IsString(recv) {
			return
		}
		// Handing out a pointer into a string's own bytes is the `data()` side of
		// `std.ffi`'s line — a pointer to *keep*, whose validity ends with the string —
		// so it is marked where every other such crossing is.
		tc.addErrorCode(member.GetLocation(), SeverityError, diag.CodeUnsafeOutsideUnsafe,
			"`cstring_ptr` hands out a pointer into the string's own bytes, so it requires an `unsafe` block or function")
	}
}

func (tc *TypeChecker) requireUnsafeCall(name string, callee *ast.LambdaExpr, call *ast.FunctionCallExpr) {
	if callee == nil || !callee.IsUnsafe || tc.inUnsafe {
		return
	}
	tc.addErrorCode(call.GetLocation(), SeverityError, diag.CodeUnsafeOutsideUnsafe,
		"calling unsafe function %q requires an `unsafe` block or function", name)
}

// checkNamedArgument checks one argument against the parameter it is passed to: contextual
// narrowing, assignability, the literal-range rule, and the borrow and allocation checks a
// `mut` or `own` parameter adds.
//
// It is a function rather than a loop body because a **variadic extern** has to run exactly
// this over its named half and something else over the rest, and two copies of an argument
// check is the shape that drifts (hazard 8) — with a soundness hole at the end of it, since
// every rule here is one a caller could otherwise slip past.
func (tc *TypeChecker) checkNamedArgument(calleeName string, param ast.Parameter, i int, arg ast.Expression) {
	if param.Type == nil {
		return // no type annotation on this parameter; cannot check
	}
	resolvedParamType := tc.resolveType(param.Type, param.GetLocation())
	// The parameter type is the argument's context while it is inferred, not only
	// afterwards — a generic callee whose variables its own arguments cannot reach is
	// solvable from the slot it is being passed into (`take(empty())`). See
	// pushExpectedType.
	restoreExpected := tc.pushExpectedType(resolvedParamType, arg.GetLocation())
	argType := tc.inferExprType(arg)
	restoreExpected()
	if argType == nil {
		return // cannot infer argument type; skip silently
	}
	paramName := param.Pattern.GetName()
	argType, reported := tc.contextualType(arg, resolvedParamType, argType)
	if reported {
		return // already named the offending value
	}
	if !tc.assignableValue(arg, argType, resolvedParamType) {
		got, want, qualified := mismatchNames(argType, resolvedParamType)
		if !qualified {
			want = param.Type // the parameter as written, unless the two need telling apart
		}
		tc.addError(arg.GetLocation(), SeverityError,
			"%s: argument %d (%s): cannot assign %s to %s",
			calleeName, i+1, paramName, got, want)
	} else {
		// The parameter type is the argument's context: push its width onto
		// untyped literal args so the backend lowers `add(200)` at the param's
		// width, not the i64 default — and its allocation flavor onto construction
		// args, because a construction's flavor is context-determined and an
		// argument position is a context. `take(Node { v: 2 })` against a `shared
		// Node` parameter built the struct *inline* and passed it by value to a
		// callee expecting a box pointer — a segfault on macOS, and on Linux the
		// typed-pointer error `'@take' defined with type 'i64 ({i64, i64, %Node}*)*'
		// but expected 'i64 (%Node)*'`. Width applies to every assignable arg, not
		// just `own` ones (width is orthogonal to ownership).
		tc.propagateExpectedType(arg, resolvedParamType)
		// And the width must actually hold it. propagateExpectedType deliberately
		// leaves an unfitting literal untyped, "expecting a downstream site to
		// report" — but an argument has no downstream, so `direct(300)` against a
		// `u8` parameter checked clean and printed 44. This is the same pairing the
		// declaration, reassignment and return positions already make; the language
		// rule is that a literal which cannot hold its value is an error in *every*
		// position.
		tc.checkLiteralRange(
			fmt.Sprintf("%s: argument %d (%s)", calleeName, i+1, paramName),
			arg, resolvedParamType)
		if param.TypeModifier == types.Mut {
			tc.checkMutArgument(calleeName, i+1, paramName, arg, resolvedParamType)
		}
		subject := fmt.Sprintf("%s: argument %d (%s)", calleeName, i+1, paramName)
		// **The flavors must match structurally, whether the parameter owns or borrows.**
		// This ran only for an `own` parameter until 09/24, on the reading that a borrow
		// merely looks at the value — but a borrow reads it *through the parameter's
		// representation*, so an inline aggregate arriving where a box is expected is
		// dereferenced as one. A `stack`-annotated argument in a `shared` parameter
		// compiled clean and segfaulted; writing the flavor out was worse than leaving it
		// off, since the unwritten spelling was caught below and the written one was not.
		tc.checkAllocationCompat(argType, resolvedParamType, arg.GetLocation(), subject)
		// **And a borrowed parameter is not allocation-polymorphic**, which the line
		// above used to say it was. A function is compiled once and its parameter has one
		// representation, so there is no context left for an Unspecified flavor to
		// inherit from at a call — the backend picked inline and read a box pointer as
		// one (09/23). Re-read the argument's type: the push above may just have given a
		// construction the parameter's flavor, which is the case that must *not* report.
		current := argType
		if updated, ok := tc.typeTable.Get(arg); ok {
			current = updated
		}
		tc.checkArgumentAllocation(subject, arg, current, resolvedParamType)
	}
}

// checkSliceBounds refuses a **provable negative** bound on `slice`, which is the rule an
// index already followed and the one position that had been left out.
//
// `xs[-1]` has been a compile error since 08/12 — an index does not count from the end, and
// in a language whose thesis is trap-over-silently-wrong the most common off-by-one deserves
// the error rather than a valid read of the wrong element. A slice bound is the same value
// in the same kind of position, and `s.slice(-1, 2)` was reaching the run-time trap
// instead. Provable → compile error here; a runtime negative → the same bounds trap as
// before, which both backends already emit.
//
// **The message cannot name `from_end`**, which is what the index rule offers: a slice takes
// two *positions* rather than one element, and the end-relative accessor answers a different
// question. The fix is to compute the position, so that is what it says.
func (tc *TypeChecker) checkSliceBounds(name string, call *ast.FunctionCallExpr) {
	// No receiver test: this runs only where `builtinMethodSignature` already resolved
	// `slice`, so the receiver is a string or an array by construction.
	if name != "slice" || len(call.Arguments) != 2 {
		return
	}
	for i, which := range []string{"start", "end"} {
		n, ok := tc.resolveConstantInt(call.Arguments[i])
		if !ok || n >= 0 {
			continue
		}
		tc.addErrorCode(call.Arguments[i].GetLocation(), SeverityError, diag.CodeIndexOutOfBounds,
			"slice %s bound %d is negative — a bound is a position, not an offset from the end; "+
				"compute it, as in `slice(0, len() - 1)`", which, n)
	}
}
