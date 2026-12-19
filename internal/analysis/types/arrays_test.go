package types

import (
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=An empty array has no element candidate. An unresolved operand
// blocks the join, and a scalar remains a distinct union constituent.
// +link=component://docs/analysis.md#数组元素类型
func TestArrayJoin(t *testing.T) {
	empty := ir.Type{Intrinsic: ir.EmptyArray, Confidence: ir.Constrained}
	number := ir.Type{Intrinsic: ir.Number, Confidence: ir.Exact}
	if !empty.Known() || empty.SameType(number) || empty.SameType(ir.Type{}) {
		t.Fatal(empty)
	}
	rows := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Layers: []ir.TypeLayer{ir.ArrayLayer}, Confidence: ir.Exact}
	for _, operands := range [][]ir.Type{{empty, rows}, {rows, empty}, {empty, rows, empty}} {
		if got := Join(operands); !got.SameType(rows) || got.Confidence != ir.Constrained {
			t.Fatal(got)
		}
	}
	if got := Join([]ir.Type{empty, empty}); !got.SameType(empty) {
		t.Fatal(got)
	}
	if got := Join([]ir.Type{rows, {}, empty}); got.Known() {
		t.Fatal(got)
	}
	if got := Join([]ir.Type{number, empty}); got.Compound == nil || len(got.Compound.Parts) != 2 || len(got.Layers) != 0 {
		t.Fatal(got)
	}
	other := rows
	other.Symbol.Anchor = ir.DeclarationRef("model", 1)
	other.Confidence = ir.Speculative
	got := Join([]ir.Type{rows, empty, other})
	if got.Confidence != ir.Speculative || !slices.Equal(got.Layers, rows.Layers) || got.Compound == nil || got.Compound.Kind != ir.Union || len(got.Compound.Parts) != 2 {
		t.Fatal(got)
	}
	for i, part := range got.Compound.Parts {
		if part.Symbol.Anchor.Declaration != i || len(part.Layers) != 0 {
			t.Fatal(part)
		}
	}
}

// +case=Spreading an array removes exactly one layer without mutating its type.
// +link=component://docs/analysis.md#数组元素类型
func TestArraySpread(t *testing.T) {
	items := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Layers: []ir.TypeLayer{ir.ArrayLayer, ir.PromiseLayer}, Confidence: ir.Exact}
	empty := ir.Type{Intrinsic: ir.EmptyArray, Confidence: ir.Constrained}
	spread := ir.ArrayElement{Spread: true}
	budget := ir.NewValueGraph(8)
	p := Projection{Charge: budget.Charge}
	got, err := p.ArrayLiteral([]ir.ArrayElement{spread, spread}, []ir.Type{empty, items})
	if err != nil || !got.SameType(items) || len(items.Layers) != 2 {
		t.Fatal(got, items)
	}
	if tpe, err := p.ArrayLiteral([]ir.ArrayElement{{}, spread}, []ir.Type{items, {Intrinsic: ir.Number}}); err != nil || tpe.Known() {
		t.Fatal(tpe)
	}
}

// +case=A union of scalar and array results consumes budget per arm.
// Repeating the solve never mutates the callback's own result type.
// +link=component://docs/analysis.md#回调返回类型
func TestArrayFlatten(t *testing.T) {
	first := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Confidence: ir.Exact}
	second := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 1)}, Confidence: ir.Speculative}
	callback := Compose(ir.Union, []ir.Type{first, ArrayOf(second)})
	budget := ir.NewValueGraph(1)
	got, err := (Projection{Charge: budget.Charge}).Flatten(ArrayOf(callback), 1)
	var limit *ir.LimitError
	if !errors.As(err, &limit) || limit.Resource != "TypeSteps" || got.Known() {
		t.Fatal(got, err)
	}
	budget = ir.NewValueGraph(3)
	got, err = (Projection{Charge: budget.Charge}).Flatten(ArrayOf(callback), 1)
	want := ArrayOf(Compose(ir.Union, []ir.Type{first, second}))
	if err != nil || !got.SameType(want) || got.Confidence != ir.Speculative || budget.Steps != 3 {
		t.Fatal(got, err)
	}
	if !callback.Compound.Parts[0].SameType(first) || !callback.Compound.Parts[1].SameType(ArrayOf(second)) {
		t.Fatal(callback)
	}
}

// +case=Project each alternative once and charge the branch budget before
// publishing a result. Array layers keep the underlying union intact.
// +link=component://docs/analysis.md#库签名实例化
func TestDistributeOverReceivers(t *testing.T) {
	a := ir.Type{Intrinsic: ir.String, Confidence: ir.Constrained}
	b := ir.Type{Intrinsic: ir.Number, Confidence: ir.Exact}
	union := Compose(ir.Union, []ir.Type{a, b})
	budget := ir.NewValueGraph(2)
	p := Projection{Charge: budget.Charge}
	seen := 0
	apply := func(t ir.Type) (ir.Type, error) {
		seen++
		if t.SameType(b) {
			return ir.Type{}, nil
		}
		return t, nil
	}
	if got, err := p.Distribute(union, apply); err != nil || got.Known() || seen != 2 || budget.Steps != 2 {
		t.Fatal(got, err, seen, budget.Steps)
	}
	if got, err := p.Distribute(ArrayOf(union), apply); err != nil || !got.SameType(ArrayOf(union)) || seen != 3 {
		t.Fatal(got, err, seen)
	}
	var limit *ir.LimitError
	if _, err := p.Distribute(union, apply); !errors.As(err, &limit) || seen != 3 {
		t.Fatal(err, seen)
	}
}
