package llvm

import (
	"testing"

	"github.com/Lyra-Language/lyra/pkg/types"
)

// TestSymbolCacheText_KeepsApartWhatNamesApart: instantiationSymbol's cache is keyed by
// this spelling, so two types whose symbols may differ must never spell alike — two
// modules' `Color` (their keys), an allocation, a size — and a shape whose symbol may
// depend on more than its fields (a type variable, a function type) is not kept at all.
func TestSymbolCacheText_KeepsApartWhatNamesApart(t *testing.T) {
	maybe := func(arg types.Type) types.ParameterizedType {
		return types.ParameterizedType{Name: "Maybe", TypeArguments: []types.Type{arg}}
	}
	i64 := types.PrimitiveType{Name: "i64"}
	pairs := [][2]types.Type{
		{
			maybe(types.UnresolvedType{Name: "Color", Key: "one::Color"}),
			maybe(types.UnresolvedType{Name: "Color", Key: "two::Color"}),
		},
		{
			maybe(types.UnresolvedType{Name: "Node"}),
			maybe(types.UnresolvedType{Name: "Node", Allocation: types.Shared}),
		},
		{
			maybe(types.NamedStructType{Name: "Pt", Key: "one::Pt"}),
			maybe(types.NamedStructType{Name: "Pt", Key: "two::Pt"}),
		},
		{
			maybe(types.StaticArrayType{ElementType: i64, Size: 4}),
			maybe(types.StaticArrayType{ElementType: i64, Size: 8}),
		},
		{
			maybe(types.NamedStructType{Name: "Pt"}),
			maybe(types.DataType{Name: "Pt"}),
		},
		{
			types.ParameterizedType{Name: "Pair", TypeArguments: []types.Type{i64, maybe(i64)}},
			types.ParameterizedType{Name: "Pair", TypeArguments: []types.Type{maybe(i64), i64}},
		},
		{
			maybe(types.TupleType{Name: "", Elements: []types.Type{i64, i64}}),
			maybe(types.TupleType{Name: "", Elements: []types.Type{i64}}),
		},
	}
	for _, pair := range pairs {
		a, okA := symbolCacheText(pair[0])
		b, okB := symbolCacheText(pair[1])
		if !okA || !okB {
			t.Errorf("%s / %s: expected both kept", pair[0], pair[1])
			continue
		}
		if a == b {
			t.Errorf("%s and %s spell alike: %q", pair[0], pair[1], a)
		}
	}
	for _, refused := range []types.Type{
		maybe(types.GenericType{Name: "t"}),
		maybe(&types.LambdaType{}),
		maybe(types.DynamicArrayType{ElementType: types.GenericType{Name: "t"}}),
	} {
		if text, ok := symbolCacheText(refused); ok {
			t.Errorf("%s was kept as %q; its symbol can depend on more than it spells", refused, text)
		}
	}
}
