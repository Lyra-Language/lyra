package typechecker

import (
	"sort"
	"strings"

	"github.com/Lyra-Language/lyra/pkg/ast"
	"github.com/Lyra-Language/lyra/pkg/ast/symbols"
	"github.com/Lyra-Language/lyra/pkg/types"
)

// Receiver-keyed overloading — resolution.
//
// A name declared more than once in a module (each declaration taking a `self` receiver
// of a different type head) resolves at the call site, against the type of the receiver.
// **There is one such site**, because UFCS desugars `m.f(x)` into `f(m, x)` before
// anything else runs: whichever way the call was written, by the time a member is chosen
// the receiver is argument 0. So `receiverAccepts` below is asked from exactly two
// places — the bare-call path and the UFCS rung that decides whether `m.f` is a method
// call at all — and they must agree, or a call would resolve differently depending on how
// it was spelled.
//
// The predicate is the same one trait dispatch uses to match an impl against a receiver
// (`unifyGenericTarget`): the function's own type variables act as wildcards binding to
// the receiver's subterms, everything else must match structurally. Sharing it is what
// makes `map` on a `Maybe<i64>` pick the `Maybe` overload for the same reason
// `impl Show for Maybe<t>` matches one.
//
// **Overlap is refused at the declaration, not here** (ast.OverloadableWith): two members
// with the same receiver head could both match, and ranking them needs a specificity
// ordering the language does not have. That is why the ambiguity branch below reports a
// compiler-side inconsistency rather than asking the user to disambiguate — reaching it
// means a set was admitted that should not have been.
//
// **The one ranking there is: concrete before generic.** A set may hold one member whose
// receiver is a bare type variable (`ast.GenericReceiverHead`); it matches everything, so
// it is dropped whenever a concrete member also matches (preferConcrete). Every site that
// picks among receiver matches applies it — this one, ufcsFunction and receiverFallback —
// or `x.min(y)` and `min(x, y)` would resolve differently.

// receiverAccepts reports whether fn's `self` parameter admits a receiver of recvType.
//
// The written `self` type has its **aliases expanded** first, because the receiver is a
// value's type and a value's type is resolved: `self: A` over `alias A = []i64` is an
// UnresolvedType naming `A`, which nominalHead reads as a head of its own, so it matched
// neither a `[]i64` nor an `A` — `ys.first()` was refused while `first(ys)`, checked by
// assignability against the resolved parameter, was accepted (10/07). Only aliases: every
// other name stays a name, which is what nominal matching compares.
func receiverAccepts(symTable *symbols.SymbolTable, fn *ast.LambdaExpr, recvType types.Type) bool {
	recv, ok := ast.ReceiverParam(fn)
	if !ok || recvType == nil {
		return false
	}
	written := expandAliases(recv.Type, symTable, fn.GetLocation())
	written = keyedReceiver(written, symTable, fn.GetLocation())
	return unifyGenericTarget(written, recvType, lambdaTypeVars(fn), map[string]types.Type{})
}

// keyedReceiver stamps a written receiver type's head with the declaration it names from
// the function's own module, so the unifier can tell two modules' same-named types apart:
// `alpha.Player`'s `bump` and `beta.Player`'s were both "a `Player`", and `p.bump()` on
// either was refused as ambiguous (10/16). A name that is no type there (a type variable)
// is left as it is.
func keyedReceiver(t types.Type, symTable *symbols.SymbolTable, loc ast.Location) types.Type {
	if symTable == nil {
		return t
	}
	switch v := t.(type) {
	case types.UnresolvedType:
		if v.Key == "" {
			if _, ok := symTable.LookupTypeFrom(v.Name, loc); ok {
				v.Key = symTable.TypeKey(v.Name, loc)
			}
		}
		return v
	case types.ParameterizedType:
		if v.Key == "" {
			if _, ok := symTable.LookupTypeFrom(v.Name, loc); ok {
				v.Key = symTable.TypeKey(v.Name, loc)
			}
		}
		return v
	}
	return t
}

// expandAliases replaces every transparent `alias X = T` alias named anywhere in t with
// what it names, as the module at loc sees the name, and leaves every other type alone.
// It needs only a symbol table, so LSP completion (UFCSCallable) asks the same question
// the checker does. An alias cycle is refused by checkTypeDecl, but completion runs on
// invalid programs, so the chain is bounded.
func expandAliases(t types.Type, symTable *symbols.SymbolTable, loc ast.Location) types.Type {
	if symTable == nil || t == nil {
		return t
	}
	depth := 0
	var leaf func(types.UnresolvedType, ast.Location) types.Type
	leaf = func(u types.UnresolvedType, at ast.Location) types.Type {
		decl, ok := symTable.LookupTypeRef(u.Name, u.Key, at)
		if !ok || !decl.IsAlias || depth >= 32 {
			return u
		}
		depth++
		defer func() { depth-- }()
		// The target's own names are the alias's declaring module's.
		return walkTypeNames(types.WithAllocation(decl.Type, u.Allocation), decl.GetLocation(), leaf, nil, nil)
	}
	return walkTypeNames(t, loc, leaf, nil, nil)
}

// receiverAcceptsValue is receiverAccepts for a receiver *expression*: an array literal's
// untyped elements are read at their default, so `[1, 2, 3].map(f)` matches a `[]t` receiver
// as `[]i64` would. Its flavor needs no allowance (09/14): `[1, 2, 3]` is a `[]T` by
// spelling, and `#[1, 2, 3].map(f)` is refused exactly as a fixed binding is.
func receiverAcceptsValue(symTable *symbols.SymbolTable, fn *ast.LambdaExpr, recvExpr ast.Expression, recvType types.Type) bool {
	if receiverAccepts(symTable, fn, recvType) {
		return true
	}
	if recvExpr == nil || recvType == nil {
		return false
	}
	return receiverAccepts(symTable, fn, promoteToDefault(recvType))
}

// resolveOverload picks the member of set that accepts a receiver of recvType.
//
// A miss returns nil and leaves the diagnostic to the caller, which knows whether the
// call was written as a method or as a plain call and can therefore phrase it in the
// reader's own terms.
//
// The receiver *expression* is passed so an untyped literal is read at its default, as the
// method-call path reads it: `min(1.5, 2.0)` must reach `self: f64` rather than fall to a
// generic member the literal also satisfies.
func (tc *TypeChecker) resolveOverload(set *ast.OverloadSet, recvExpr ast.Expression, recvType types.Type) *ast.LambdaExpr {
	if set == nil {
		return nil
	}
	var matches []*ast.LambdaExpr
	for _, member := range set.Members {
		lam, ok := member.Value.(*ast.LambdaExpr)
		if !ok || !receiverAcceptsValue(tc.symTable, lam, recvExpr, recvType) {
			continue
		}
		matches = append(matches, lam)
	}
	matches = preferConcrete(matches)
	switch len(matches) {
	case 0:
		return nil
	case 1:
		return matches[0]
	}
	// Unreachable for a set that passed registration; see the header.
	tc.addError(matches[1].GetLocation(), SeverityError,
		"internal: %q has two overloads accepting a %s receiver", set.Name, recvType)
	return nil
}

// preferConcrete drops the generic fallbacks (`self: t`) from a list of receiver matches
// when a concrete member also matched — the one specificity rule the language has. With
// no concrete match the list is returned as it was, so a fallback still answers alone.
func preferConcrete(matches []*ast.LambdaExpr) []*ast.LambdaExpr {
	concrete := make([]*ast.LambdaExpr, 0, len(matches))
	for _, fn := range matches {
		if !ast.IsGenericReceiver(fn) {
			concrete = append(concrete, fn)
		}
	}
	if len(concrete) == 0 {
		return matches
	}
	return concrete
}

// overloadReceiverTypes renders a set's receiver types for a diagnostic, sorted so the
// message does not depend on declaration order in a way a reader would have to know.
func overloadReceiverTypes(set *ast.OverloadSet) string {
	seen := make([]string, 0, len(set.Members))
	for _, member := range set.Members {
		lam, ok := member.Value.(*ast.LambdaExpr)
		if !ok {
			continue
		}
		if recv, ok := ast.ReceiverParam(lam); ok && recv.Type != nil {
			seen = append(seen, recv.Type.String())
		}
	}
	sort.Strings(seen)
	return strings.Join(seen, ", ")
}

// inferOverloadedCall type-checks a call whose callee names an overload set: the member
// is chosen by the first argument's type, then the call is checked against that member
// exactly as a call to a singly-declared function is.
//
// The receiver is argument 0 whether or not the call was written method-style, so this
// runs after the UFCS desugar and needs no notion of it.
func (tc *TypeChecker) inferOverloadedCall(set *ast.OverloadSet, call *ast.FunctionCallExpr) types.Type {
	if len(call.Arguments) == 0 {
		tc.addError(call.GetLocation(), SeverityError,
			"%s is overloaded on its receiver (%s), so it needs one to pick between them — call it as `receiver.%s(…)` or pass the receiver as the first argument",
			set.Name, overloadReceiverTypes(set), set.Name)
		return nil
	}
	recvType := tc.inferExprType(call.Arguments[0])
	if recvType == nil {
		return nil
	}
	recvType = tc.resolveType(recvType, call.Arguments[0].GetLocation())
	member := tc.resolveOverload(set, call.Arguments[0], recvType)
	if member == nil {
		// The scope chain settled on *this* set, and nothing in it takes this receiver.
		// Another reachable module may still declare the name for it — see
		// receiverFallback for why that is not the scope chain's job to find.
		if fn, ok := tc.receiverFallback(set.Name, recvType, call); ok {
			tc.noteResolvedCallee(call, fn)
			return tc.inferLambdaCall(set.Name, fn, call)
		}
		tc.addError(call.Arguments[0].GetLocation(), SeverityError,
			"no overload of %s takes a %s receiver; it is overloaded on %s",
			set.Name, recvType, overloadReceiverTypes(set))
		return nil
	}
	tc.noteResolvedCallee(call, member)
	return tc.inferLambdaCall(set.Name, member, call)
}

// receiverFallback finds a reachable declaration of name whose `self` parameter accepts
// recvType, for a **bare call** whose name the scope chain resolved to something that does
// not.
//
// This is the call-form half of what `ufcsFunction` does for `m.f(x)`. A method call has
// never gone through the scope chain — it gathers every reachable declaration and picks by
// receiver — while a bare call resolves a *name*, module → prelude → global, and stops at
// the first hit. So the two spellings disagreed: with `map` for `Box` in an imported module
// and `map` in the prelude, `b.map(f)` resolved and `map(b, f)` reported "no overload of
// map takes a Box receiver", because the prelude's scope sits nearer than the global one
// the import exports into. Same call, same receiver, two answers.
//
// **It runs only after the scope chain has failed**, which is what keeps it additive: a
// name that resolves to something accepting the receiver is untouched, so a local
// declaration still wins and nothing that compiles today changes meaning. Only the case
// that was an error becomes a resolution.
//
// Reachability and ambiguity are the method form's rules exactly (`ufcsImportedIn`, and a
// surviving tie is reported rather than broken), because they are the same question — this
// is not a second dispatch mechanism, it is the same one reached from the other spelling.
func (tc *TypeChecker) receiverFallback(name string, recvType types.Type, call *ast.FunctionCallExpr) (*ast.LambdaExpr, bool) {
	loc := call.GetLocation()
	var matches []*ast.LambdaExpr
	for _, fn := range tc.symTable.FunctionsNamed(name) {
		if _, isReceiver := ast.ReceiverParam(fn); !isReceiver {
			continue
		}
		if !tc.ufcsImported(name, fn, loc) || !receiverAccepts(tc.symTable, fn, recvType) {
			continue
		}
		matches = append(matches, fn)
	}
	matches = preferConcrete(matches)
	switch len(matches) {
	case 0:
		return nil, false
	case 1:
		// The callee's own span: this path runs *after* the desugaring, so
		// `call.Function` is the synthesized identifier the walk will meet.
		recv, _ := ast.ReceiverParam(matches[0])
		tc.noteUFCSModule(matches[0], recv, loc, call.Function.GetLocation())
		return matches[0], true
	}
	if local := tc.localCandidate(matches, loc); local != nil {
		return local, true
	}
	tc.addError(loc, SeverityError,
		"%s is ambiguous for a %s receiver: %s each define one — name the one you mean through its module",
		name, recvType, tc.modulesOf(matches))
	return nil, false
}

// noteResolvedCallee records which declaration a call resolved to, for the passes that
// run after this one.
//
// Ownership and use-after-move both re-resolve a callee by name in order to read its
// parameter modes, and an overloaded name cannot be resolved that way — the name alone
// does not say which member. Recording the answer here is the same move the MethodTable
// makes for trait dispatch: the pass that *did* the resolution publishes it, rather than
// three passes each re-deriving it and drifting.
func (tc *TypeChecker) noteResolvedCallee(call *ast.FunctionCallExpr, fn *ast.LambdaExpr) {
	if tc.typeTable == nil || call == nil || fn == nil {
		return
	}
	tc.typeTable.SetCallee(call, fn)
}

// bareCalleeFor returns the declaration a bare call should use: the one the scope chain
// resolved, unless that one takes a `self` receiver it does not accept while another
// reachable declaration of the name does.
//
// The single-declaration counterpart of the fallback in inferOverloadedCall, and the same
// asymmetry: with `is_some` for `Box` in an imported module, `b.is_some()` resolved and
// `is_some(b)` reported *"cannot infer type variable t from these arguments"* — the
// prelude's `is_some<t>(self: Maybe<t>)` being what the scope chain reached first, and the
// message describing a unification failure rather than the resolution that went wrong.
//
// Only a **receiver** function gives way. A plain function whose first argument does not
// fit is an ordinary argument-type error and must stay one; dispatching there would turn a
// typo into a call to something else entirely.
func (tc *TypeChecker) bareCalleeFor(name string, resolved *ast.LambdaExpr, call *ast.FunctionCallExpr) *ast.LambdaExpr {
	if _, isReceiver := ast.ReceiverParam(resolved); !isReceiver || len(call.Arguments) == 0 {
		return resolved
	}
	argType := tc.inferExprType(call.Arguments[0])
	if argType == nil {
		return resolved
	}
	argType = tc.resolveType(argType, call.Arguments[0].GetLocation())
	if receiverAccepts(tc.symTable, resolved, argType) {
		return resolved
	}
	if fn, ok := tc.receiverFallback(name, argType, call); ok {
		tc.noteResolvedCallee(call, fn)
		return fn
	}
	// No reachable alternative: keep the resolved one so the error is about this call's
	// arguments, which is what it is.
	return resolved
}

// checkOverloadAliasOverlap refuses two members of one overload set whose receivers are
// one type spelled through an alias — `self: A` beside `self: []i64` with `alias A = []i64`.
//
// Registration (ast.OverloadableWith) compares the *written* heads, `A` and `[]`, because
// it runs in the collector before an alias can be resolved; its premise that a written
// name is a sound discriminant holds for every nominal type and fails only for a
// transparent alias. Here the alias is known, so the overlap is refused with
// registration's own wording, and the later member leaves the set as a refusal there
// would have left it: one diagnostic at the declaration, rather than an ambiguity at
// every call site.
func (tc *TypeChecker) checkOverloadAliasOverlap() {
	names := make([]string, 0, len(tc.symTable.OverloadSets))
	for name := range tc.symTable.OverloadSets {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		set := tc.symTable.OverloadSets[name]
		seen := map[string]*ast.VarDeclStmt{}
		kept := set.Members[:0:0]
		for _, member := range set.Members {
			head, ok := tc.expandedReceiverHead(member)
			if !ok {
				kept = append(kept, member)
				continue
			}
			if prior, clash := seen[head]; clash {
				tc.addError(member.GetLocation(), SeverityError,
					"function %q is already defined at %s. Both take a `%s` receiver once "+
						"the alias is expanded — overloads are told apart by their receiver's "+
						"type, so two of one type cannot be", set.Name, describeDecl(prior), head)
				continue
			}
			seen[head] = member
			kept = append(kept, member)
		}
		set.Members = kept
	}
}

// expandedReceiverHead is ast.ReceiverHead with the `self` type's aliases expanded. A
// generic receiver, or a member registration already explained, has none to compare.
func (tc *TypeChecker) expandedReceiverHead(member *ast.VarDeclStmt) (string, bool) {
	if head, reason := ast.ReceiverHead(member); reason != "" || head == ast.GenericReceiverHead {
		return "", false
	}
	lam, ok := member.Value.(*ast.LambdaExpr)
	if !ok {
		return "", false
	}
	recv, ok := ast.ReceiverParam(lam)
	if !ok {
		return "", false
	}
	return types.HeadName(expandAliases(recv.Type, tc.symTable, lam.GetLocation()))
}

// describeDecl names where a function binding was declared the way the collector's
// "already defined" message does: the function's own position, file first.
func describeDecl(decl *ast.VarDeclStmt) string {
	loc := decl.Value.GetLocation()
	return loc.File + ":" + loc.Pretty()
}
