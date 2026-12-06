package llvm

import (
	"fmt"

	"github.com/llir/llvm/ir"
	"github.com/llir/llvm/ir/constant"
	"github.com/llir/llvm/ir/enum"
	lltypes "github.com/llir/llvm/ir/types"
	"github.com/llir/llvm/ir/value"

	"github.com/Lyra-Language/lyra/pkg/ast"
	"github.com/Lyra-Language/lyra/pkg/types"
)

// Array comprehensions — `[ x in xs | x > 0 | x * 2 ]` lowered to a fill loop.
//
// The shape is: allocate one box, walk the generators as nested loops, and store each
// result that survives the guards at a running count. The count — not the capacity —
// becomes the box's length at the end.
//
// **Capacity is the product of the sources' upper bounds, and the box is allocated at that
// size before anything is known about how many elements survive.** A guard filters, so the
// final length is somewhere between zero and the capacity, and there are only three ways to
// handle that: run the generators twice (once to count, once to fill), grow the box as it
// fills, or over-allocate once and record the real length. Running twice is wrong rather
// than slow — a guard may call a function, and evaluating it twice per element makes the
// number of calls a detail of the lowering. Growing pays a realloc and a copy per doubling
// on the *mapping* comprehension too, which is the common case and the one that never
// over-allocates at all. Over-allocating keeps every guard evaluated exactly once and costs
// a mapping comprehension nothing. That is the trade recorded here so a future change knows
// what it is undoing.
//
// **The unused tail is then handed back** (shrinkCompBuffer), because over-allocating is a
// transient the fill loop needs and not a property the result should keep: a filter of a
// million elements down to ten would otherwise hold the million-element buffer for as long
// as its result is alive. One `realloc` on the way out buys that back, and it is emitted
// only where the capacity can actually exceed the count — a guard, or a source whose bound
// is an over-approximation — so `[f(x) for x in xs]` is untouched.
//
// **A source drives its own loop** (`compSource.emit`) rather than exposing an index. The
// first version assumed every source could answer "the value at index i", which is true of
// an array and of a range but *not* of a string: UTF-8 is variable width, so its walk is a
// byte cursor whose advance is whatever the decoder just consumed. Letting each source emit
// its own loop is what admits all three without a shape per kind leaking into the nesting.
//
// **The capacity must bound the loop by construction, not by agreement.** Writing past the
// box is memory corruption, so it is not enough for the count formula to *match* the loop
// under the conditions the author expects — the loop has to be incapable of running more
// times than the capacity allows. An array's is its length. A string's is its **byte**
// length, which bounds its rune count because no encoded rune is shorter than a byte. A
// range's is computed up front and the loop then runs exactly that many times (see
// rangeSource), so a degenerate step yields an empty array rather than a fill loop racing
// past the allocation.
//
// **A source that names an earlier clause has no capacity to multiply in**, because it is a
// different array on each iteration of that clause: `[row in grid, cell in row | cell]`. It
// is lowered inside the loop it depends on, and the comprehension grows instead of filling
// (emitDynArrayPush, as over a sequence): the same three options as above, and running twice
// is still wrong, so growing is what is left. Only such a comprehension pays for it. A source
// that names no earlier clause is still evaluated once, before the loops, beside one that does.
//
// **A `?`, `return`, `break` or `continue` can leave with the box half built** (holdCompBox).
// It is nobody's yet: no binding holds it and the wrapper around lowerExpr hasn't seen it, so
// for as long as the loops run it sits in a managed frame of its own, which every way out
// already releases. Only a comprehension that can leave does this, and a fill then keeps the
// box's length current per element, for the drop glue; the rest pay nothing.

// compSource is a generator's source reduced to what the fill loop needs.
type compSource struct {
	capacity value.Value // an upper bound on the iteration count, for the allocation
	elemLL   lltypes.Type
	// overApprox says the capacity is a bound the iteration will not generally reach — a
	// string's byte length against its rune count. A guard is the other way the count can
	// come in under the capacity; between them they decide whether the shrink is emitted.
	overApprox bool
	// emit runs body once per element, having written that element into slot. It returns
	// the block execution continues in after the loop.
	emit func(block *ir.Block, slot value.Value, body func(*ir.Block) (*ir.Block, error)) (*ir.Block, error)
}

// lowerArrayComp lowers a comprehension to a freshly allocated `[]T`.
func (l *lowerer) lowerArrayComp(block *ir.Block, e *ast.ArrayCompExpr) (value.Value, *ir.Block, error) {
	compType, ok := l.recordedType(e)
	if !ok {
		return nil, nil, fmt.Errorf("llvm: no type recorded for an array comprehension")
	}
	dynType, ok := compType.(types.DynamicArrayType)
	if !ok {
		return nil, nil, fmt.Errorf("llvm: an array comprehension must have a dynamic array type, got %s", compType)
	}
	elemLL, err := l.lowerType(dynType.ElementType)
	if err != nil {
		return nil, nil, err
	}
	elemSize, elemAlign, ok := SizeAndAlign(l.resolveForLayout(dynType.ElementType))
	if !ok {
		return nil, nil, fmt.Errorf("llvm: cannot size array comprehension element type %s", dynType.ElementType)
	}
	stride := bufferStride(elemSize, elemAlign)

	// A sequence source has no length to size the box from, so the comprehension grows.
	// Alone it is the growing path of its own (seq_lower.go); beside other clauses it is a
	// source lowered at its own depth, as one naming an earlier clause is (seqSource).
	seqClauses := make([]bool, len(e.Generators))
	for i := range e.Generators {
		if srcType, ok := l.recordedType(e.Generators[i].Value); ok && isSeqType(srcType) {
			if len(e.Generators) == 1 {
				return l.lowerSeqComp(block, e, &e.Generators[i], dynType)
			}
			seqClauses[i] = true
		}
	}

	// The generator bindings belong to the comprehension, exactly as a loop variable
	// belongs to its loop: scope them so they cannot leak into what follows.
	defer l.pushLocalScope()()

	// A source naming no earlier clause is materialized **once, before the loops**, which
	// is what makes the capacity computable up front. One that names an earlier clause
	// stays nil here: emitCompLoops lowers it inside the loop it depends on. So does a
	// sequence, which has no value to materialize: it is inlined where it is consumed.
	dependent := dependentClauses(e.Generators)
	grows := false
	sources := make([]*compSource, len(e.Generators))
	for i := range e.Generators {
		if dependent[i] || seqClauses[i] {
			grows = true
			continue
		}
		var src compSource
		src, block, err = l.lowerCompSource(block, &e.Generators[i])
		if err != nil {
			return nil, nil, err
		}
		sources[i] = &src
	}

	boxTy := DynArrayBoxType(elemLL)
	if grows {
		box := l.dynArrayAlloc(block, boxTy, elemLL, i64c(0), i64c(0), int64(stride))
		defer l.holdCompBox(block, e, box, dynType)()
		after, err := l.emitCompLoops(block, e, sources, elemLL, 0, func(b *ir.Block, result value.Value) *ir.Block {
			return l.emitDynArrayPush(b, boxTy, box, result, int64(stride))
		})
		if err != nil {
			return nil, nil, err
		}
		// Doubling leaves a tail, and a fill's reason to hand one back holds here too.
		count := after.NewLoad(lltypes.I64, dynArrayLenPtr(after, boxTy, box))
		capacity := after.NewLoad(lltypes.I64, dynArrayCapPtr(after, boxTy, box))
		return box, l.shrinkCompBuffer(after, boxTy, elemLL, box, capacity, count, int64(stride)), nil
	}

	capacity := sources[0].capacity
	for _, src := range sources[1:] {
		capacity = block.NewMul(capacity, src.capacity)
	}

	// Length 0 for now: the count is only known once the guards have run, and is stored
	// at the end. The buffer is sized at the capacity, which is the over-allocation this
	// file's header comment explains.
	box := l.dynArrayAlloc(block, boxTy, elemLL, i64c(0), capacity, int64(stride))
	defer l.holdCompBox(block, e, box, dynType)()
	canLeave := ast.CanLeave(e)

	countSlot := block.Parent.Blocks[0].NewAlloca(lltypes.I64)
	block.NewStore(i64c(0), countSlot)

	after, err := l.emitCompLoops(block, e, sources, elemLL, 0, func(b *ir.Block, result value.Value) *ir.Block {
		n := b.NewLoad(lltypes.I64, countSlot)
		b.NewStore(result, dynArrayElemPtr(b, boxTy, box, n))
		next := b.NewAdd(n, i64c(1))
		b.NewStore(next, countSlot)
		if canLeave {
			b.NewStore(next, dynArrayLenPtr(b, boxTy, box))
		}
		return b
	})
	if err != nil {
		return nil, nil, err
	}
	// The *count*, not the capacity: the box holds as many elements as survived the guards.
	count := after.NewLoad(lltypes.I64, countSlot)
	after.NewStore(count, dynArrayLenPtr(after, boxTy, box))
	if overAllocates(e, sources) {
		after = l.shrinkCompBuffer(after, boxTy, elemLL, box, capacity, count, int64(stride))
	}
	return box, after, nil
}

// holdCompBox keeps box in a managed frame of its own while the loops run, if anything in the
// comprehension can leave them, and answers what ends that. The frame is popped and not
// released: the path that finishes the loops hands the box on as the comprehension's value.
func (l *lowerer) holdCompBox(block *ir.Block, e *ast.ArrayCompExpr, box value.Value, dynType types.DynamicArrayType) func() {
	if !ast.CanLeave(e) {
		return func() {}
	}
	slot := block.Parent.Blocks[0].NewAlloca(box.Type())
	block.NewStore(box, slot)
	l.pushManagedFrame()
	l.addManagedBinding(slot, dynType)
	return l.popManagedFrame
}

// overAllocates reports whether this comprehension's count can come in under its capacity,
// which is the only case the shrink is worth emitting for. A guard rejects elements; a
// string source's byte-length bound exceeds its rune count for anything non-ASCII. With
// neither, every iteration stores and the buffer is already exactly the right size.
func overAllocates(e *ast.ArrayCompExpr, sources []*compSource) bool {
	if len(e.Guards) > 0 {
		return true
	}
	for _, src := range sources {
		if src.overApprox {
			return true
		}
	}
	return false
}

// shrinkCompBuffer hands back the tail the fill loop did not use, once the count is known.
//
// **Guarded at run time as well as at compile time**: `overAllocates` says the count *can*
// be short, this says whether it *is*. A guard nothing rejects pays one compare here and no
// realloc at all.
//
// Two details are load-bearing. **The new size is never zero** — `realloc(p, 0)` is
// permitted to free `p` and answer null, and a `[]T`'s buffer pointer is non-null by
// construction (dynArrayAlloc mallocs even at capacity zero), so an emptied comprehension
// keeps a one-element allocation rather than acquiring a null the rest of the backend does
// not expect. And **a failed shrink changes nothing**: realloc may answer null without
// touching the old block, so the stores go through a select and the box keeps the buffer
// and capacity it already had. Growing cannot take that option — a null there has nowhere
// to put the element — which is why push stores unconditionally and this does not.
func (l *lowerer) shrinkCompBuffer(block *ir.Block, boxTy *lltypes.StructType, elemLL lltypes.Type,
	box, capacity, count value.Value, stride int64,
) *ir.Block {
	fn := block.Parent
	shrink := fn.NewBlock("")
	done := fn.NewBlock("")
	block.NewCondBr(block.NewICmp(enum.IPredSLT, count, capacity), shrink, done)

	newCap := shrink.NewSelect(shrink.NewICmp(enum.IPredSGT, count, i64c(0)), count, i64c(1))
	elemPtrTy := lltypes.NewPointer(elemLL)
	i8ptr := lltypes.NewPointer(lltypes.I8)
	oldBuf := shrink.NewLoad(elemPtrTy, dynArrayElemsPtr(shrink, boxTy, box))
	newBuf := shrink.NewCall(l.reallocFunc(),
		shrink.NewBitCast(oldBuf, i8ptr),
		shrink.NewMul(newCap, i64c(stride)))
	kept := shrink.NewICmp(enum.IPredNE, newBuf, constant.NewNull(i8ptr))
	shrink.NewStore(shrink.NewSelect(kept, shrink.NewBitCast(newBuf, elemPtrTy), oldBuf),
		dynArrayElemsPtr(shrink, boxTy, box))
	shrink.NewStore(shrink.NewSelect(kept, newCap, capacity), dynArrayCapPtr(shrink, boxTy, box))
	shrink.NewBr(done)
	return done
}

// emitCompLoops emits generator `depth`'s loop, recursing for the generators inside it and
// emitting the guard-and-store at the innermost level.
//
// Recursion rather than iteration because each loop's body *is* the next loop: the blocks
// have to nest, and the innermost body is the only one that stores.
//
// **The clause's name is bound here, on the way in**, so a source lowered at this depth sees
// exactly the clauses before it: a later clause's name still means whatever it meant outside.
// The slot is what the loop writes per iteration, so the guards and result read it as an
// ordinary local. A managed temporary a dependent source makes is released where the region
// its block dominates ends (flushStmtTemps), which is the enclosing loop's back-edge — after
// this loop, once per iteration.
func (l *lowerer) emitCompLoops(block *ir.Block, e *ast.ArrayCompExpr, sources []*compSource, elemLL lltypes.Type,
	depth int, store func(*ir.Block, value.Value) *ir.Block,
) (*ir.Block, error) {
	if depth == len(sources) {
		return l.emitCompBody(block, e, elemLL, store)
	}
	gen := &e.Generators[depth]
	src := sources[depth]
	if src == nil {
		lowered, next, err := l.lowerCompSource(block, gen)
		if err != nil {
			return nil, err
		}
		src, block = &lowered, next
	}
	slot := block.Parent.Blocks[0].NewAlloca(src.elemLL)
	l.locals[gen.Identifier] = slot
	srcType, _ := l.recordedType(gen.Value)
	elem := arrayElementType(srcType)
	if seqElement, ok := seqElem(srcType); ok {
		elem = seqElement
	}
	return src.emit(block, slot, func(body *ir.Block) (*ir.Block, error) {
		endIteration, err := l.holdLoopVar(body, gen.Value, slot, src.elemLL, elem)
		if err != nil {
			return nil, err
		}
		end, err := l.emitCompLoops(body, e, sources, elemLL, depth+1, store)
		if err != nil {
			return nil, err
		}
		return end, endIteration(end)
	})
}

// emitCompBody is the innermost level: test the guards, and on success hand the result to
// store, which answers the block it left off in. Every comprehension ends here: the fill
// loop's store writes at its count and the growing paths' push.
func (l *lowerer) emitCompBody(block *ir.Block, e *ast.ArrayCompExpr, elemLL lltypes.Type,
	store func(*ir.Block, value.Value) *ir.Block,
) (*ir.Block, error) {
	fn := block.Parent
	skip := fn.NewBlock("")

	// Guards are conjunctive and short-circuit: each one that fails jumps straight to
	// `skip`, so a later guard is not evaluated for an element an earlier one rejected.
	// That matters for the same reason the single-evaluation property above does — a
	// guard may call a function.
	cur := block
	for _, guard := range e.Guards {
		v, next, err := l.lowerExpr(cur, guard)
		if err != nil {
			return nil, err
		}
		pass := fn.NewBlock("")
		next.NewCondBr(v, pass, skip)
		cur = pass
	}

	result, cur, err := l.lowerExpr(cur, e.Result)
	if err != nil {
		return nil, err
	}
	if diverged(result, cur) {
		return skip, nil
	}
	result, err = l.coerceAggregateElem(cur, result, elemLL, e.Result)
	if err != nil {
		return nil, err
	}
	store(cur, result).NewBr(skip)
	return skip, nil
}

// countedSource builds a source that runs exactly `count` times, binding `at(i)` each time.
// Arrays and ranges are both this; only the binding differs.
func countedSource(count value.Value, elemLL lltypes.Type, at func(b *ir.Block, i value.Value) value.Value) compSource {
	return walkedSource(count, elemLL, at, func(b *ir.Block, i value.Value) value.Value {
		return b.NewICmp(enum.IPredSLT, i, count)
	})
}

// walkedSource is countedSource with its own test for going on, which may stop short of the
// count and never past it, so the capacity still bounds the loop.
func walkedSource(count value.Value, elemLL lltypes.Type, at, inBounds func(b *ir.Block, i value.Value) value.Value) compSource {
	return compSource{
		capacity: count,
		elemLL:   elemLL,
		emit: func(block *ir.Block, slot value.Value, body func(*ir.Block) (*ir.Block, error)) (*ir.Block, error) {
			fn := block.Parent
			iSlot := fn.Blocks[0].NewAlloca(lltypes.I64)
			block.NewStore(i64c(0), iSlot)

			cond := fn.NewBlock("")
			bodyBlock := fn.NewBlock("")
			inc := fn.NewBlock("")
			exit := fn.NewBlock("")
			block.NewBr(cond)

			i := cond.NewLoad(lltypes.I64, iSlot)
			cond.NewCondBr(inBounds(cond, i), bodyBlock, exit)

			ib := bodyBlock.NewLoad(lltypes.I64, iSlot)
			bodyBlock.NewStore(at(bodyBlock, ib), slot)
			bodyEnd, err := body(bodyBlock)
			if err != nil {
				return nil, err
			}
			if bodyEnd.Term == nil {
				bodyEnd.NewBr(inc)
			}
			ic := inc.NewLoad(lltypes.I64, iSlot)
			inc.NewStore(inc.NewAdd(ic, i64c(1)), iSlot)
			inc.NewBr(cond)
			return exit, nil
		},
	}
}

// dependentClauses says, per clause, whether its source mentions an earlier clause's name —
// `[ xs in grid, x in xs | x ]`.
//
// By name, so a source whose own lambda or nested comprehension merely reuses the name counts
// too. That is the safe side: it costs that source an evaluation per iteration and the
// comprehension its up-front capacity, where the other mistake reads a binding with no value.
func dependentClauses(generators []ast.Generator) []bool {
	dependent := make([]bool, len(generators))
	bound := map[string]bool{}
	for i := range generators {
		gen := &generators[i]
		if gen.Value != nil {
			ast.WalkExpr(gen.Value, func(ast.Statement) bool { return true }, func(x ast.Expression) bool {
				if id, ok := x.(*ast.IdentifierExpr); ok && bound[id.Name] {
					dependent[i] = true
				}
				return true
			})
		}
		bound[gen.Identifier] = true
	}
	return dependent
}

// lowerCompSource reduces a generator's source to a capacity and a loop emitter.
func (l *lowerer) lowerCompSource(block *ir.Block, gen *ast.Generator) (compSource, *ir.Block, error) {
	srcType, ok := l.recordedType(gen.Value)
	if !ok {
		return compSource{}, nil, fmt.Errorf("llvm: no type recorded for a comprehension clause's source")
	}
	if _, isRange := srcType.(types.RangeType); isRange {
		return l.rangeSource(block, gen)
	}
	if types.IsString(srcType) {
		return l.stringSource(block, gen)
	}
	if elem, ok := seqElem(srcType); ok && isSeqType(srcType) {
		return l.seqSource(block, gen, elem)
	}
	switch it := srcType.(type) {
	case types.StaticArrayType:
		var (
			arrPtr  value.Value
			arrayTy *lltypes.ArrayType
			err     error
		)
		if types.AllocationOf(srcType) == types.Shared {
			arrPtr, arrayTy, block, err = l.sharedArrayPayloadPtr(block, gen.Value)
		} else {
			arrPtr, arrayTy, block, err = l.arrayLValue(block, gen.Value)
		}
		if err != nil {
			return compSource{}, nil, err
		}
		return countedSource(i64c(int64(it.Size)), arrayTy.ElemType, func(b *ir.Block, i value.Value) value.Value {
			return b.NewLoad(arrayTy.ElemType, b.NewGetElementPtr(arrayTy, arrPtr, i64c(0), i))
		}), block, nil
	case types.DynamicArrayType:
		elem, err := l.lowerType(it.ElementType)
		if err != nil {
			return compSource{}, nil, err
		}
		boxTy := DynArrayBoxType(elem)
		var box value.Value
		box, block, err = l.lowerExpr(block, gen.Value)
		if err != nil {
			return compSource{}, nil, err
		}
		length := block.NewLoad(lltypes.I64, dynArrayLenPtr(block, boxTy, box))
		return walkedSource(length, elem, func(b *ir.Block, i value.Value) value.Value {
			return b.NewLoad(elem, dynArrayElemPtr(b, boxTy, box, i))
		}, func(b *ir.Block, i value.Value) value.Value {
			return dynArrayWalkInBounds(b, boxTy, box, i, length)
		}), block, nil
	}
	// The grammar admits an identifier, a range, an array literal or a string literal as a
	// source, so reaching here means an identifier bound to something none of the above —
	// a tuple, a struct. Those are not iterable at all (the typechecker says so first),
	// which makes this the backstop rather than a deferral.
	return compSource{}, nil, fmt.Errorf(
		"llvm: a comprehension over %s is not implemented — a clause's source must be an array, a range, or a string", srcType)
}

// seqSource is a sequence beside other clauses: the producer inlined at this clause's depth
// (lowerSeqConsume), the body run for each element it yields. **It has no capacity**, so a
// comprehension holding one grows (lowerArrayComp), and it is lowered inside the loops before
// it, as a source naming an earlier clause is — so it runs once per iteration of the clauses
// before it, whether or not it names one, as a `for` over it nested in theirs would. A
// sequence *value* (a binding holding a coroutine) is pulled where it was left: walked whole
// on the first iteration, it yields nothing on the next, as that nested `for` would find it.
func (l *lowerer) seqSource(block *ir.Block, gen *ast.Generator, elem types.Type) (compSource, *ir.Block, error) {
	elemLL, err := l.lowerType(elem)
	if err != nil {
		return compSource{}, nil, err
	}
	return compSource{
		elemLL: elemLL,
		emit: func(block *ir.Block, slot value.Value, body func(*ir.Block) (*ir.Block, error)) (*ir.Block, error) {
			return l.lowerSeqConsume(block, gen.Value, func(b *ir.Block, element value.Value) (*ir.Block, error) {
				b.NewStore(element, slot)
				return body(b)
			})
		},
	}, block, nil
}

// rangeSource walks `start..<end` / `start..<=end` with an optional step.
//
// **The iteration count is computed first and the loop then runs exactly that many times**,
// rather than the loop re-testing `i < end` as a for-in loop does. That is what makes the
// capacity a real bound instead of a prediction: a comprehension writes into a box sized
// from this count, so a loop that could outrun it would corrupt memory rather than produce
// a wrong answer. Deriving the count once and driving the loop from it means the two cannot
// disagree, whatever the bounds and step turn out to be at run time.
//
// A non-positive step yields a count of zero — an empty array. That answer diverges from
// `for-in`, which traps on a runtime non-positive step (08/12): here the count is computed
// up front, so "never advances" has a defined size, where a re-testing loop's only
// alternatives are a trap or the runaway it used to be. The division is guarded against a
// zero divisor for the same reason: `sdiv` by zero is undefined, and undefined is not an
// acceptable answer to a degenerate range.
func (l *lowerer) rangeSource(block *ir.Block, gen *ast.Generator) (compSource, *ir.Block, error) {
	rng, ok := gen.Value.(*ast.RangeExpr)
	if !ok {
		return compSource{}, nil, fmt.Errorf("llvm: a comprehension's range source is not a range expression (%T)", gen.Value)
	}
	iType, _ := l.rangeIntType(rng)

	coerce := func(b *ir.Block, ex ast.Expression) (value.Value, *ir.Block, error) {
		v, b, err := l.lowerExpr(b, ex)
		if err != nil {
			return nil, nil, err
		}
		vi, ok := v.Type().(*lltypes.IntType)
		if !ok {
			return nil, nil, fmt.Errorf("llvm: range bound is not an integer (%s)", v.Type())
		}
		if vi.BitSize != iType.BitSize {
			vs, _ := l.getIntSignedness(ex)
			v = coerceIntWidth(b, v, vs, iType)
		}
		return v, b, nil
	}
	start, block, err := coerce(block, rng.Start)
	if err != nil {
		return compSource{}, nil, err
	}
	end, block, err := coerce(block, rng.End)
	if err != nil {
		return compSource{}, nil, err
	}
	var step value.Value = constant.NewInt(iType, 1)
	if rng.Step != nil {
		if step, block, err = coerce(block, rng.Step); err != nil {
			return compSource{}, nil, err
		}
	}

	// span is always measured *along* the range's direction, so the count arithmetic below
	// is the same for both: a descending range spans start - end. Direction comes from the
	// operator, never from which bound is larger — `5..<1` is an ascending range that
	// happens to be empty, and must produce nothing rather than quietly counting down.
	descending := types.RangeDescends(rng.EndOperator)
	var span value.Value
	if descending {
		span = block.NewSub(start, end)
	} else {
		span = block.NewSub(end, start)
	}
	if !types.RangeExcludesEnd(rng.EndOperator) {
		span = block.NewAdd(span, constant.NewInt(iType, 1))
	}
	zero := constant.NewInt(iType, 0)
	stepPos := block.NewICmp(enum.IPredSGT, step, zero)
	spanPos := block.NewICmp(enum.IPredSGT, span, zero)
	// A zero divisor is undefined even on a path whose result is discarded, so the divisor
	// is made safe before the division rather than after.
	safeStep := block.NewSelect(stepPos, step, constant.NewInt(iType, 1))
	// ceil(span / step), for a positive span and step.
	rounded := block.NewAdd(block.NewSub(span, constant.NewInt(iType, 1)), safeStep)
	raw := block.NewSDiv(rounded, safeStep)
	count := block.NewSelect(block.NewAnd(stepPos, spanPos), raw, zero)

	// The counter is i64 (every fill loop's is); the bound value is computed in the range's
	// own width, so `x` is typed exactly as the typechecker recorded it.
	count64 := widenIndexToI64(block, count, iType)
	return countedSource(count64, iType, func(b *ir.Block, i value.Value) value.Value {
		idx := narrowIndexFrom64(b, i, iType)
		offset := b.NewMul(idx, step)
		if descending {
			return b.NewSub(start, offset)
		}
		return b.NewAdd(start, offset)
	}), block, nil
}

// widenIndexToI64 / narrowIndexFrom64 move between the fill loop's i64 counter and a
// range's own integer width. A range's count is non-negative by construction (rangeSource
// clamps it), so the widening is a zero-extend and the narrowing cannot lose a value the
// loop will actually reach.
func widenIndexToI64(block *ir.Block, v value.Value, from *lltypes.IntType) value.Value {
	switch {
	case from.BitSize == 64:
		return v
	case from.BitSize < 64:
		return block.NewZExt(v, lltypes.I64)
	default:
		return block.NewTrunc(v, lltypes.I64)
	}
}

func narrowIndexFrom64(block *ir.Block, v value.Value, to *lltypes.IntType) value.Value {
	switch {
	case to.BitSize == 64:
		return v
	case to.BitSize < 64:
		return block.NewTrunc(v, to)
	default:
		return block.NewZExt(v, to)
	}
}

// stringSource walks a string's **runes**, UTF-8 decoded.
//
// This is the source the index model could not serve: a rune's width is whatever the
// decoder just consumed, so the walk is a byte cursor rather than an index. The capacity is
// the **byte** length, which bounds the rune count because no encoded rune occupies less
// than one byte — an over-approximation exactly like a guard's, and safe for the same
// reason.
func (l *lowerer) stringSource(block *ir.Block, gen *ast.Generator) (compSource, *ir.Block, error) {
	str, block, err := l.lowerExpr(block, gen.Value)
	if err != nil {
		return compSource{}, nil, err
	}
	if !isStringLLVMType(str.Type()) {
		return compSource{}, nil, fmt.Errorf("llvm: a comprehension's string source did not lower to a string (%s)", str.Type())
	}
	data := block.NewExtractValue(str, 0)
	byteLen := block.NewExtractValue(str, 1)
	decode := l.utf8DecodeFunc()

	return compSource{
		capacity:   byteLen,
		elemLL:     lltypes.I32, // a rune
		overApprox: true,        // bytes bound runes; anything non-ASCII decodes to fewer
		emit: func(block *ir.Block, slot value.Value, body func(*ir.Block) (*ir.Block, error)) (*ir.Block, error) {
			fn := block.Parent
			entry := fn.Blocks[0]
			biSlot := entry.NewAlloca(lltypes.I64) // byte cursor
			cpSlot := entry.NewAlloca(lltypes.I32) // decode out-param
			block.NewStore(i64c(0), biSlot)

			cond := fn.NewBlock("")
			bodyBlock := fn.NewBlock("")
			inc := fn.NewBlock("")
			exit := fn.NewBlock("")
			block.NewBr(cond)

			bi := cond.NewLoad(lltypes.I64, biSlot)
			cond.NewCondBr(cond.NewICmp(enum.IPredULT, bi, byteLen), bodyBlock, exit)

			biB := bodyBlock.NewLoad(lltypes.I64, biSlot)
			n := bodyBlock.NewCall(decode, data, biB, cpSlot)
			bodyBlock.NewStore(bodyBlock.NewLoad(lltypes.I32, cpSlot), slot)
			bodyEnd, err := body(bodyBlock)
			if err != nil {
				return nil, err
			}
			if bodyEnd.Term == nil {
				bodyEnd.NewBr(inc)
			}
			biI := inc.NewLoad(lltypes.I64, biSlot)
			inc.NewStore(inc.NewAdd(biI, n), biSlot) // advance by the decoded byte count
			inc.NewBr(cond)
			return exit, nil
		},
	}, block, nil
}
