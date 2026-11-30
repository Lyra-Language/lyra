package llvm

import (
	"fmt"
	"strings"

	"github.com/Lyra-Language/lyra/pkg/ast"
	"github.com/Lyra-Language/lyra/pkg/types"
	"github.com/Lyra-Language/lyra/pkg/typetable"
)

// Per-module type identity, the backend half.
//
// A type name is not program-wide: two modules may each declare a private `Point`, and a
// module may declare its own `Maybe` over the prelude's. The symbol table settles which
// declaration a name means with declKey — resolution to a uniform `<module>::<name>`
// identity key — and `l.structTypes` has to be keyed the same way, or the second `Point`
// finds the first one's registered LLVM struct and is lowered against the wrong layout. (It was: two same-named private structs emitted one `%Point`
// carrying the union of both field lists, which clang rejected as a redefinition.)
//
// **The asking module is ambient rather than threaded**, unlike the function path's
// `funcKey(name, loc)`. It has to be: a resolved `NamedStructType` reaching `lowerType`
// carries only a name — the location where it was written is long gone — and lowerType is
// reached from essentially every expression. What the backend does have is the item it is
// currently lowering, which belongs to exactly one module. So the module is set once per
// top-level item and read by the key function, which then asks the symbol table — the same
// authority the front end asks, so the two cannot disagree about which declaration a name
// means.
//
// **The one place the ambient module is the wrong answer is a declaration's own field
// types**, and that is what `types.UnresolvedType.Key` is for. `pub struct Outer { xs:
// []Inner }` over a private `Inner` is walked — released, compared, sized — by whichever
// module *holds* an `Outer`, and that module has no `Inner`: the lookup failed outright
// (`unknown named type "Inner"`), and where the holder had an `Inner` of its own it found
// that one and lowered `Outer` against the wrong layout. The typechecker stamps those
// nested names with the declaration they resolve to (stampDeclaredNames), and every lookup
// here prefers it: `lookupNamedTypeKeyed`, `lookupTypeDeclKeyed`, `declLocOfKeyed`, and
// `dropKey` for the drop- and retain-glue caches, whose key was the bare name and so gave two
// modules' same-named structs one glue function (the retain glue's until 10/23, with a
// resolved type's own `Key` asked first). A name written *outside* a declaration carries no
// key and still means what the module being lowered says it means.

// enterModuleOf sets the location lookups are made *from* — a position inside the item
// being lowered — and returns a function restoring the previous one. Save/restore rather
// than assignment because lowering nests: a field of `one`'s struct may materialize a
// generic declared in `two`.
//
// A location rather than a module path, so the backend deals in the same currency as
// every other caller (LookupTypeFrom, ownership.OwnsManaged) and the symbol table keeps
// sole authority over the file → module step.
func (l *lowerer) enterModuleOf(loc ast.Location) func() {
	previous := l.currentLoc
	l.currentLoc = loc
	return func() { l.currentLoc = previous }
}

// typeKey is the key a named type is registered and found under, as the code currently
// being lowered sees it — and, where that module has no such name, as the module that
// requested the specialization being lowered sees it (specSiteKey).
func (l *lowerer) typeKey(name string) string {
	if l.res == nil || l.res.SymbolTable == nil {
		return name
	}
	key := l.res.SymbolTable.TypeKey(name, l.currentLoc)
	if key == name {
		// The resolver's pass-through: nothing the current module can see declares it.
		if site := l.specSiteKey(name); site != "" {
			return site
		}
	}
	return key
}

// specSiteKey is the key `name` has in the module that requested the specialization
// currently being lowered, or "" when there is none to ask about — outside a
// specialization, or when it resolves nothing there either.
//
// **A type argument's names belong to the caller.** Lowering a specialization enters the
// generic function's module, so the names in its own signature resolve; a type argument
// is substituted in from the call site, and a declaration there may be invisible from the
// callee's module — private, or an entry-module type no library imports. A bare name
// argument is found by lookupNamedType's fallback; a *generic* one (`Slot<i64>` inside
// `Maybe<Slot<i64>>`) goes through typeKey and lookupTypeDecl instead, which had no
// fallback, so the prelude's `is_some` on a `Maybe<Slot<i64>>` could not lay out its
// parameter (09/13). All three now ask the site second, so they cannot disagree.
func (l *lowerer) specSiteKey(name string) string {
	if l.res == nil || l.res.SymbolTable == nil || l.specSite.File == "" {
		return ""
	}
	key := l.res.SymbolTable.TypeKey(name, l.specSite)
	if key == name || key == l.res.SymbolTable.TypeKey(name, l.currentLoc) {
		return ""
	}
	return key
}

// llvmTypeName is the name an emitted LLVM type definition carries.
//
// The **program-wide** declaration of a name — the prelude's, an export's, or the entry
// module's, exactly one per name — keeps that name verbatim, so the emitted IR reads
// `%Maybe` and `%Node` rather than a mangled key, and is unchanged from the bare-key
// era for everything that was expressible then. Every other declaration of the name (a
// private one, or one shadowing the program-wide meaning) is mangled from its
// module-qualified key, which is what keeps two same-named types two LLVM types.
func (l *lowerer) llvmTypeName(key, name string) string {
	// key == name is the resolver's pass-through: no declaration owns the name, which
	// is every *synthetic* name — a generic instantiation symbol (`Box$i64`) is
	// registered raw and is already unique, so it keeps its spelling.
	if key == name || l.keyIsProgramWide(key, name) {
		return name
	}
	return mangleTypeKey(key)
}

// keyIsProgramWide reports whether key identifies the declaration that a context-free
// reference to name means — the one declaration per name entitled to the verbatim
// spelling in emitted IR.
func (l *lowerer) keyIsProgramWide(key, name string) bool {
	if l.res == nil || l.res.SymbolTable == nil {
		return key == name
	}
	canonical, ok := l.res.SymbolTable.ProgramWideTypeKey(name)
	return ok && canonical == key
}

// lookupTypeDecl resolves a named type to its declaration as the module being lowered
// sees it. The backend's equivalent of the front end's LookupTypeFrom — and the reason a
// bare SymbolTable.LookupType is wrong here: it cannot see a private declaration at all,
// and hands back a same-named one from another module when there is one.
func (l *lowerer) lookupTypeDecl(name string) (*ast.TypeDeclStmt, bool) {
	if l.res == nil || l.res.SymbolTable == nil {
		return nil, false
	}
	if decl, ok := l.res.SymbolTable.LookupTypeFrom(name, l.currentLoc); ok {
		return decl, true
	}
	// Second, as typeKey does: a type argument's declaration lives where the
	// specialization was requested. See specSiteKey.
	if l.specSite.File != "" {
		if decl, ok := l.res.SymbolTable.LookupTypeFrom(name, l.specSite); ok {
			return decl, true
		}
	}
	// Last, **a name that carries no key means one declaration from anywhere**
	// (KeyAmbiguousTypes leaves a type unkeyed only where it is declared once), so it is
	// that declaration however far its type argument has travelled. Neither site above
	// need see it: `Ev`, `main`'s private event type, sits five generic levels down in
	// `Maybe<Entry<string, Cached<Ev>>>`, and where a non-generic function of `main`'s takes a
	// `LayoutCache<Ev>` that instantiation is first laid out outside any specialization,
	// from `ui.layout`'s private `Cached`, which cannot see `Ev`: "cannot lay out data type
	// Maybe" until 10/30. Accepted only if the declaration found is itself unkeyed, so a
	// name a pass forgot to key still fails loudly.
	if decl, ok := l.res.SymbolTable.LookupType(name); ok && types.NominalKey(decl.Type) == "" {
		return decl, true
	}
	return nil, false
}

// instantiationSymbol is the name a generic instantiation is registered under —
// `Box$i64`, prefixed by the declaring module when the declaration is not program-wide,
// so `one`'s private `Box<i64>` and `two`'s are two layouts rather than one.
//
// An instantiation is registered under this symbol as both key and name: it is already
// mangled, already unique, and unlike a plain declaration there is no separate "readable"
// spelling to preserve.
//
// **Kept once worked out, by the type as written and where it is asked**: resolving each
// argument to the bottom (a `Maybe<Studio>` walks the whole of `Studio`) at every call was
// a third of Vega's lowering (11/29). The answer depends on the type, on `currentLoc` and
// on `specSite` — whole locations, since a name qualified at a position resolves there
// (`QualifiedAt`) — and on nothing else, for the shapes [symbolCacheText] spells; any other
// is worked out every time.
func (l *lowerer) instantiationSymbol(p types.ParameterizedType) string {
	text, ok := symbolCacheText(p)
	if !ok {
		return l.workOutInstantiationSymbol(p)
	}
	key := symbolKey{at: l.currentLoc, site: l.specSite, text: text}
	if symbol, ok := l.symbols[key]; ok {
		return symbol
	}
	symbol := l.workOutInstantiationSymbol(p)
	if l.symbols == nil {
		l.symbols = map[symbolKey]string{}
	}
	l.symbols[key] = symbol
	return symbol
}

type symbolKey struct {
	at, site ast.Location
	text     string
}

// symbolCacheText spells t with everything its symbol can depend on — every name's key and
// allocation, a static array's size — when t is made only of shapes held whole by those
// fields. ok false for any other (a type variable, which a specialization's substitution
// may settle; a function type, whose parameters carry more than a type): not kept.
func symbolCacheText(t types.Type) (string, bool) {
	var b strings.Builder
	ok := spellForCache(&b, t)
	return b.String(), ok
}

func spellForCache(b *strings.Builder, t types.Type) bool {
	switch v := t.(type) {
	case types.PrimitiveType:
		fmt.Fprintf(b, "P%s;", v.Name)
	case types.UnresolvedType:
		fmt.Fprintf(b, "U%q%q%q;", v.Name, v.Key, v.Allocation)
	case types.ParameterizedType:
		fmt.Fprintf(b, "G%q%q%q%d(", v.Name, v.Key, v.Allocation, len(v.TypeArguments))
		for _, a := range v.TypeArguments {
			if !spellForCache(b, a) {
				return false
			}
		}
		b.WriteString(")")
	// A struct or data type already resolved is named by its name and key, never its
	// body (types.IdentityString), and resolveForLayout keeps both.
	case types.NamedStructType:
		fmt.Fprintf(b, "N%q%q%q;", v.Name, v.Key, v.Allocation)
	case types.DataType:
		fmt.Fprintf(b, "T%q%q%q;", v.Name, v.Key, v.Allocation)
	case types.TupleType:
		fmt.Fprintf(b, "(%q%q%q%d", v.Name, v.Key, v.Allocation, len(v.Elements))
		for _, e := range v.Elements {
			if !spellForCache(b, e) {
				return false
			}
		}
		b.WriteString(")")
	case types.DynamicArrayType:
		fmt.Fprintf(b, "D%q(", v.Allocation)
		if !spellForCache(b, v.ElementType) {
			return false
		}
		b.WriteString(")")
	case types.StaticArrayType:
		fmt.Fprintf(b, "S%d%q%q(", v.Size, v.SizeVar, v.Allocation)
		if !spellForCache(b, v.ElementType) {
			return false
		}
		b.WriteString(")")
	case types.WeakType:
		b.WriteString("W(")
		if !spellForCache(b, v.Inner) {
			return false
		}
		b.WriteString(")")
	case types.RawPointerType:
		fmt.Fprintf(b, "R%t(", v.IsMut)
		if !spellForCache(b, v.Pointee) {
			return false
		}
		b.WriteString(")")
	default:
		return false
	}
	return true
}

func (l *lowerer) workOutInstantiationSymbol(p types.ParameterizedType) string {
	// The arguments are **resolved** before they are mangled, because a type alias is
	// transparent: `alias Idx = i64` does not name a type of its own, so `Maybe<Idx>` and
	// `Maybe<i64>` are one instantiation and must produce one symbol. Left unresolved, a
	// declared return type mangled as `Maybe$Idx` while the value constructed for it
	// mangled as `Maybe$i64`, and the function emitted `ret %Maybe$i64` against a declared
	// `%"Maybe$Idx"` result — which clang rejects outright.
	//
	// This is the named-tuple rendering bug arriving from the opposite direction: there a
	// *nominal* type was being expanded into its elements when it should have stayed its
	// name, here a *transparent* one was staying its name when it should have been
	// expanded.
	//
	// **resolveForLayout, not resolveNamedType**, because the alias can sit anywhere in
	// the argument, not only at its head: `Maybe<(Idx, Len)>` failed identically one
	// level in, the alias surviving inside the tuple that the top-level resolver never
	// enters. resolveForLayout is the walk that already recurses through every composite,
	// and it collapsing a newtype to its base — the reason it first looked like the wrong
	// tool — is *correct here*: a newtype is nominal to the typechecker and transparent
	// to codegen (todo.md, generic newtypes), so two instantiations that share a layout
	// sharing a symbol is the truth of the matter, not a conflation.
	args := make([]types.Type, len(p.TypeArguments))
	for i, a := range p.TypeArguments {
		args[i] = l.identityForm(l.resolveForLayout(a))
	}
	symbol := typetable.TypeSymbol(p.Name, args)
	key := p.Key
	if _, ok := l.lookupTypeDeclKeyed(key, p.Name); key == "" || !ok {
		key = l.typeKey(p.Name)
	}
	if key == p.Name || l.keyIsProgramWide(key, p.Name) {
		return symbol
	}
	return mangleTypeKey(strings.TrimSuffix(key, p.Name)) + symbol
}

// identityForm finishes what resolveForLayout leaves undone **for naming**: it replaces
// each unresolved name that a type is spelled from with its declaration's type, which
// carries the declaration key, so that a type argument renders one way however it
// arrived.
//
// **resolveForLayout stops at pointers, and naming cannot** (09/18). Layout has no reason
// to look inside a `[]T`, `^T`, `weak T` or `shared T`: each is one pointer wide whatever
// it points at, and pointers are where recursive types live, so not looking is what keeps
// `struct Node { kids: []Node }` finite. But a name identifies its declaration only inside
// the module that wrote it, and a name declared in two modules must carry its key
// (types.IdentityString). So `Maybe<[]Entry>` — with `Entry` declared in the program and
// also, as the HashMap's, in `std.collections` — reached here as a keyed `NamedStructType`
// from one path and a bare `UnresolvedType` from another, named two instantiations,
// `Maybe$DynamicArray_entry_Entry_` and `Maybe$DynamicArray_Entry_`, and llir panicked
// storing one into a slot of the other. `Maybe<Entry>` was fine: at the top level of an
// argument, resolveForLayout resolves the name itself.
//
// **It never descends into a nominal type's fields**, only through the structural
// composites a type is *spelled* from — the same ones qualifyNominal renders — so a
// recursive type terminates here too: the declaration's type is substituted, not walked.
func (l *lowerer) identityForm(t types.Type) types.Type {
	switch v := t.(type) {
	case types.UnresolvedType:
		if decl, ok := l.lookupTypeDeclKeyed(v.Key, v.Name); ok && decl != nil {
			return types.WithAllocation(decl.Type, v.Allocation)
		}
		return t
	case types.DynamicArrayType:
		v.ElementType = l.identityForm(v.ElementType)
		return v
	case types.StaticArrayType:
		v.ElementType = l.identityForm(v.ElementType)
		return v
	case types.WeakType:
		v.Inner = l.identityForm(v.Inner)
		return v
	case types.RawPointerType:
		v.Pointee = l.identityForm(v.Pointee)
		return v
	case types.TupleType:
		if !types.IsAnonymousTupleName(v.Name) {
			return v
		}
		elems := make([]types.Type, len(v.Elements))
		for i, e := range v.Elements {
			elems[i] = l.identityForm(e)
		}
		v.Elements = elems
		return v
	case types.ParameterizedType:
		args := make([]types.Type, len(v.TypeArguments))
		for i, a := range v.TypeArguments {
			args[i] = l.identityForm(a)
		}
		v.TypeArguments = args
		return v
	case *types.LambdaType:
		// A function type is spelled from its parameters and result, so a name in either
		// renders keyed too: `Maybe<(i64) -> Event>`, with `Event` declared in the program
		// and in `bindings.sdl3`, named `Maybe$_i64_____entry_Event` from one path and
		// `Maybe$_i64_____Event` from another until this case (10/22).
		// A copy: the type is shared with the tables it came from.
		fn := *v
		fn.Parameters = make([]types.ParameterType, len(v.Parameters))
		for i, p := range v.Parameters {
			p.Type = l.identityForm(p.Type)
			fn.Parameters[i] = p
		}
		if fn.ReturnType.Type != nil {
			fn.ReturnType.Type = l.identityForm(fn.ReturnType.Type)
		}
		return &fn
	}
	return t
}
