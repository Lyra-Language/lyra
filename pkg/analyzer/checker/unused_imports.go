package checker

import (
	"fmt"
	"strings"

	"github.com/Lyra-Language/lyra/pkg/ast"
	"github.com/Lyra-Language/lyra/pkg/ast/symbols"
	diag "github.com/Lyra-Language/lyra/pkg/diagnostic"
	"github.com/Lyra-Language/lyra/pkg/types"
)

// CheckUnusedImports walks all top-level ImportStmt nodes and warns for any
// imported name (member alias/name, or module alias) that never appears as an
// identifier reference anywhere in the program.
//
// `used` carries what this check cannot see for itself (typechecker.ImportedModulesUsed);
// its zero value is fine for a caller with no typechecker pass. Two spellings reach an
// import without writing the name it bound, and the syntactic test below is blind to both:
// a **UFCS call** writes no module name — `m.map(f)`, not `maybe.map(m, f)` — and a
// **trait-method or operator dispatch** writes no trait name — `(7).tag()`, not
// `Tag::tag(7)`. The import is exactly what permitted each, so without this the warning
// tells you to delete an import the program needs.
func CheckUnusedImports(program *ast.Program, used ImportUse) []diag.Diagnostic {
	// Collected **per file**, because `program` spans every unit the import graph pulled
	// in: an imported module's own source mentions its own types constantly, so a
	// program-wide set answers "is this name used anywhere" when the question is "is it
	// used *here*". Invisible while only identifiers were counted — a declaration's own
	// name is not one — and immediate once type positions were, since `std.math`'s impl
	// methods take `self: Complex<t>` and every unused `import std.math.{ Complex }`
	// stopped warning.
	// Two scans of the same tree, differing in one thing: whether a callee a UFCS call
	// synthesized counts as a reference. `refsByFile` says "is this name used at all",
	// which is what keeps the existing warning honest; `writtenByFile` says "is it used in
	// a way the import list enabled", which is what the new one asks.
	refsByFile := collectRefsByFile(program, nil)
	writtenByFile := collectRefsByFile(program, used.Callees)

	var warnings []diag.Diagnostic
	for _, node := range program.Statements {
		stmt, ok := node.(*ast.ImportStmt)
		if !ok {
			continue
		}
		loc := stmt.GetLocation()
		refs := refsByFile[loc.File]
		// A module this file called into method-style is used, whatever its name does or
		// does not appear in the source — the name-based tests below cannot see such a
		// use at all.
		//
		// **It exempts the statement, not its members.** This skipped the whole import
		// until 09/25, which was right for the question then being asked ("is this import
		// needed?") and hid two others: a member that is genuinely unused sitting beside
		// one that is used method-style, and a member that is *only* used method-style and
		// so needs no listing. Both are reported below, and both are only sayable because
		// the module-level use is known — "drop the name, keep the import" is advice that
		// depends on the import staying.
		usedAsModule := used.Modules[loc.File][modulePath(stmt)]
		if usedAsModule && len(stmt.Members) == 0 {
			continue
		}
		dispatched := used.Names[loc.File]
		// **The list as the module's only reach.** A method call needs its module imported
		// in some form (09/22), so where this file calls into the module method-style and
		// none of the listed names is used otherwise, the list is what keeps those calls
		// compiling: "never used" would advise deleting the line and breaking them. The
		// receiver's type is spared outright (in `dispatched`, 12/09); this is the rest — a
		// method on a generic receiver, or one on a type the list does not name.
		onlyReach := usedAsModule
		for _, m := range stmt.Members {
			effective := m.Name
			if m.Alias != "" {
				effective = m.Alias
			}
			if dispatched[m.Name] || refs[effective] {
				onlyReach = false
			}
		}

		switch {
		case len(stmt.Members) > 0:
			// Named member imports: `import foo.{ a, b as c }`
			for _, m := range stmt.Members {
				effective := m.Name
				if m.Alias != "" {
					effective = m.Alias
				}
				if strings.HasPrefix(effective, "_") {
					continue
				}
				// A trait this file dispatched to is used. Keyed on `m.Name`, the
				// **declared** name, not the effective one: the trait knows what it is
				// called, not what this import chose to call it, so `import lib.{ Tag as
				// T }` matches here exactly as the unaliased form does.
				if dispatched[m.Name] {
					continue
				}
				if !refs[effective] {
					message := fmt.Sprintf("imported name %q is never used", effective)
					if onlyReach {
						message = fmt.Sprintf(
							"imported name %q is never used, but this import is what lets "+
								"the file call %s's functions method-style — write `import %s` "+
								"rather than deleting it",
							effective, modulePath(stmt), modulePath(stmt))
					}
					warnings = append(warnings, diag.Diagnostic{
						Location: m.Location,
						Severity: diag.SeverityWarning,
						Code:     diag.CodeUnusedImport,
						Message:  message,
						Tags:     []diag.Tag{diag.TagUnnecessary},
					})
					continue
				}
				// **Used, but not through the import.** Every reference to this name is a
				// callee a method call synthesized, and a method call does not require the
				// name in the list (09/22) — so the module import alone would compile, and
				// the name is doing no work.
				//
				// Silent when another imported module exports it, because there the list
				// is load-bearing: it is what breaks the tie, and deleting the name turns
				// a working call into "receiver.f is ambiguous". The guard is deliberately
				// coarse — any other exporter the file reaches, not just one whose
				// receiver would clash — since a warning that advises a change the compiler then refuses
				// is worse than one not shown.
				if !usedAsModule || writtenByFile[loc.File][effective] ||
					ambiguousElsewhere(used, stmt, m.Name) {
					continue
				}
				warnings = append(warnings, diag.Diagnostic{
					Location: m.Location,
					Severity: diag.SeverityWarning,
					Code:     diag.CodeUnusedImport,
					Message: fmt.Sprintf(
						"imported name %q is only ever called method-style, which needs no "+
							"import of the name — `import %s` alone is enough. Drop it from "+
							"the list, or write a call that uses it (`%s(receiver, …)`)",
						effective, modulePath(stmt), effective),
					Tags: []diag.Tag{diag.TagUnnecessary},
				})
			}

		case stmt.Alias != "":
			// Module alias import: `import foo.bar as baz`
			if strings.HasPrefix(stmt.Alias, "_") {
				continue
			}
			if !refs[stmt.Alias] && !dispatched[stmt.Alias] {
				warnings = append(warnings, diag.Diagnostic{
					Location: loc,
					Severity: diag.SeverityWarning,
					Code:     diag.CodeUnusedImport,
					Message:  fmt.Sprintf("imported alias %q is never used", stmt.Alias),
					Tags:     []diag.Tag{diag.TagUnnecessary},
				})
			}

		default:
			// Plain import: `import foo.bar` — bound name is last path component.
			if len(stmt.Path) == 0 {
				continue
			}
			name := stmt.Path[len(stmt.Path)-1].Name
			if strings.HasPrefix(name, "_") {
				continue
			}
			if !refs[name] && !dispatched[name] {
				warnings = append(warnings, diag.Diagnostic{
					Location: loc,
					Severity: diag.SeverityWarning,
					Code:     diag.CodeUnusedImport,
					Message:  fmt.Sprintf("imported module %q is never used", name),
					Tags:     []diag.Tag{diag.TagUnnecessary},
				})
			}
		}
	}
	return warnings
}

// ImportUse is what the unused-import check cannot determine from the syntax, gathered by
// the typechecker (ImportedModulesUsed).
//
// **Two granularities, because the two resolutions differ in what they can name.** A UFCS
// call resolves to a function the member list admitted, and the call site names neither
// the module nor — after desugaring — anything the import wrote, so the whole import is
// what has to be spared: `Modules` is file → module path. A dispatch does have a name to
// point at, the trait's, so `Names` is file → declared trait name and only that member is
// spared. Sparing the whole import there would silence its other members, which turns one
// wrong warning into several missing ones.
type ImportUse struct {
	// Modules maps a file to the module paths it reached through a UFCS call.
	Modules map[string]map[string]bool
	// Names maps a file to the *declared* names of traits it reached by dispatch, and of
	// namespaces a qualified constructor or literal named (`shapes.Circle(2)`).
	Names map[string]map[string]bool
	// Callees maps a file to the spans of the callees a UFCS call synthesized, so a
	// reference made *only* that way can be told from a bare one. See UFCSCallees.
	Callees map[string]map[ast.Location]bool
	// Exports answers which modules export a name **that a method call in the given file
	// could reach** (typechecker.UFCSReachableExporters), for the ambiguity guard below.
	// Nil is fine: the guard then stays silent, which is the safe direction.
	Exports func(file, name string) []string
}

// ambiguousElsewhere reports whether another module this file can reach also exports
// name, in which case the import list is what chooses between them and the name must stay.
//
// **Reach, not existence.** Until 10/02 this asked whether any loaded module exported the
// name, and what is loaded is the entry's whole import graph — so the warning on one file
// came and went with the entry: Vega's `import project.{ is_empty }` warned when a file
// was checked alone and not under `vega.lyra`, whose graph loads `std.collections` (and
// its `is_empty`) for a `parse_args` nowhere near that file. A module the file does not
// import is never a UFCS candidate there, so it cannot be what the list breaks a tie with.
//
// Answers true when it cannot tell — a nil `Exports` is a caller with no symbol table, and
// silence is the safe direction for advice to delete something.
func ambiguousElsewhere(used ImportUse, stmt *ast.ImportStmt, name string) bool {
	if used.Exports == nil {
		return true
	}
	own := modulePath(stmt)
	for _, module := range used.Exports(stmt.GetLocation().File, name) {
		if module != own {
			return true
		}
	}
	return false
}

// modulePath renders an import's dotted module path ("util.math"), the form the
// typechecker records a resolution-reached module under.
func modulePath(stmt *ast.ImportStmt) string {
	parts := make([]string, len(stmt.Path))
	for i, p := range stmt.Path {
		parts[i] = p.Name
	}
	return strings.Join(parts, ".")
}

// collectRefsByFile returns, per source file, the set of all names referenced in it — as an
// identifier, as a struct literal's type, or **in a type position**.
//
// The last two were missing until 08/14, and between them they are how an imported *type*
// is used: `Complex { re: … }` names it as a literal, `(c: Complex<f64>)` and
// `-> Complex<f64>` name it in a signature, and neither is an IdentifierExpr — a type is
// not an expression at all, so the expression walk could not see it however far it
// descended. So `import std.math.{ Complex }` warned as unused in a program that fails to
// compile without it (`undefined struct type "Complex"`), which is precisely the failure
// the UFCS note above describes: advice to delete an import the program needs.
//
// Over-collecting is the safe direction here and is deliberate. Every name in every type
// counts as a reference, so an import can only ever be reported unused when the name
// genuinely appears nowhere — a false *absence* is a warning nobody can act on correctly,
// while a false presence is only a warning not shown.
func collectRefsByFile(
	program *ast.Program, skip map[string]map[ast.Location]bool,
) map[string]map[string]bool {
	byFile := make(map[string]map[string]bool)
	for _, node := range program.Statements {
		stmt, ok := node.(ast.Statement)
		if !ok {
			continue
		}
		loc := stmt.GetLocation()
		file := loc.File
		refs, seen := byFile[file]
		if !seen {
			refs = make(map[string]bool)
			byFile[file] = refs
		}
		noteType := func(t types.Type) {
			if t != nil {
				types.CollectTypeNames(t, refs)
			}
		}
		// A trait is written where a bound, a supertrait or an impl head names it — none
		// of them a type or an identifier, so neither test above saw them, and an import
		// the program needs for `impl Bus for TestBus` was reported unused. Invisible until
		// 09/28, when that impl stopped compiling without the import (the gate had let a
		// written trait name resolve unimported).
		noteBounds := func(params []ast.GenericParam) {
			for _, p := range params {
				for _, bound := range p.Constraints {
					refs[bound] = true
				}
			}
		}
		noteSignature := func(sig *types.LambdaType) {
			if sig == nil {
				return
			}
			for _, p := range sig.Parameters {
				noteType(p.Type)
			}
			noteType(sig.ReturnType.Type)
		}
		// A constructor written in a pattern (`Circle =>`, `Square(n) =>`, `Pt { x, y }`)
		// is a use of its import like any other, but patterns are not expressions and the
		// walks below do not enter them — so an imported constructor matched on and never
		// built warned as unused until 09/29. A binder's name is collected too: a nullary
		// constructor and a binding are one shape until the typechecker has looked, and
		// over-collecting only ever withholds a warning.
		notePatterns := func(node ast.AstNode) {
			for _, p := range ast.PatternsOf(node) {
				ast.WalkPattern(p, func(sub ast.Pattern) bool {
					switch pt := sub.(type) {
					case *ast.DataPattern:
						refs[pt.Name] = true
					case *ast.StructPattern:
						refs[pt.Name] = true
					case *ast.IdentifierPattern:
						refs[pt.Name] = true
					}
					return true
				})
			}
		}
		// Named, so a struct's field defaults — expressions the walk does not enter — are
		// walked with them (below).
		var onStmt func(ast.Statement) bool
		var onExpr func(ast.Expression) bool
		onStmt = func(s ast.Statement) bool {
			for _, name := range ast.ConstRefNames(s) {
				refs[name] = true
			}
			notePatterns(s)
			switch st := s.(type) {
			case *ast.VarDeclStmt:
				noteType(st.Type)
				noteBounds(st.GenericParams)
			case *ast.TraitImplStmt:
				refs[st.TraitName] = true
				noteBounds(st.GenericParams)
				for _, c := range st.Constraints {
					for _, bound := range c.TraitBounds {
						refs[bound] = true
					}
				}
			case *ast.ExternDeclStmt:
				// An extern's signature is a `*types.LambdaType` on the declaration,
				// not a LambdaExpr in the tree, so the expression walk below never
				// reaches it. That is the whole of an extern's type surface — it has
				// no body — so without this the only way to *use* an imported type at
				// the boundary warned as unused: `import std.ffi.{ CLong }` beside
				// `unsafe extern pure labs: (CLong) -> CLong` advised deleting the
				// import the program cannot compile without.
				noteSignature(st.Signature)
			case *ast.TraitDeclStmt:
				// The same shape one declaration kind over: a trait's method
				// *signatures* are LambdaTypes too, and a trait is where an imported
				// type is most likely to be named without any body mentioning it. A
				// default method's body is a LambdaClause the walk does reach.
				for _, m := range st.Methods {
					noteSignature(m.Signature)
				}
				for _, bound := range st.Bounds {
					refs[bound] = true
				}
				noteBounds(st.GenericParams)
			case *ast.TypeDeclStmt:
				noteBounds(st.GenericParams)
				// A declaration's *members* are what mention other types;
				// CollectTypeNames stops at a nominal head, which is right for a use
				// (`Pair` mentions `Pair`) and wrong here, where the head is the thing
				// being declared and the fields are the references.
				switch dt := st.Type.(type) {
				case types.NamedStructType:
					for _, f := range dt.Fields {
						noteType(f.Type)
						// A default is a use where it is written, not only where a literal
						// leaves the field out and the typechecker fills it in: a module of
						// types — a generated view's state, say — constructs none of them,
						// and `n: i64 = seven()` warned its import of `seven` unused.
						if def, ok := f.DefaultValue.(ast.Expression); ok && def != nil {
							ast.WalkExpr(def, onStmt, onExpr)
						}
					}
				case types.DataType:
					for _, ctor := range dt.Constructors {
						for _, p := range ctor.Params {
							noteType(p)
						}
					}
				default:
					noteType(st.Type)
				}
			}
			return true
		}
		onExpr = func(e ast.Expression) bool {
			for _, name := range ast.ConstRefNames(e) {
				refs[name] = true
			}
			notePatterns(e)
			switch ex := e.(type) {
			case *ast.DataConstructorExpr:
				// `Square(2)`, and a nullary `Circle` once the collector knows it for one.
				refs[ex.Constructor] = true
			case *ast.FunctionCallExpr:
				// A turbofish names a type where no annotation does: `layout::<StudioEvent>(…)`
				// warned its only import unused until 10/29, and deleting it was lyra-E001.
				for _, arg := range ex.GenericArguments {
					noteType(arg)
				}
			case *ast.TupleLiteralExpr:
				// A named tuple or newtype built by its name — `Name("x")` — is the same
				// shape; an anonymous tuple's name is empty.
				if ex.Name != "" {
					refs[ex.Name] = true
				}
				for _, arg := range ex.GenericArguments {
					noteType(arg)
				}
			case *ast.IdentifierExpr:
				// A callee a UFCS call synthesized is not a *written* reference to the
				// name: `x.f()` wrote `f` after a dot, which finds the function whether
				// or not the import lists it. Skipping it here is what lets the member
				// loop below tell "used" from "used in a way the import did not enable".
				if !skip[loc.File][ex.GetLocation()] {
					refs[ex.Name] = true
				}
			case *ast.StructInstanceExpr:
				refs[ex.Name] = true
			case *ast.TraitMethodPathExpr:
				refs[ex.TraitName] = true
			case *ast.LambdaExpr:
				for _, p := range ex.Parameters {
					noteType(p.Type)
				}
				noteType(ex.ReturnType.Type)
				noteBounds(ex.GenericParams)
				for _, bounds := range ex.GenericBounds {
					for _, bound := range bounds {
						refs[bound] = true
					}
				}
			}
			return true
		}
		ast.WalkStmt(stmt, onStmt, onExpr)
	}
	// A type written through a namespace, `p: shapes.Pt`, is a use of the namespace. (A
	// constructor or literal written so was erased before this runs, and its use arrives
	// in ImportUse.Names instead.)
	for _, refs := range byFile {
		for name := range refs {
			if namespace, _, ok := symbols.SplitQualified(name); ok {
				refs[namespace] = true
			}
		}
	}
	return byFile
}
