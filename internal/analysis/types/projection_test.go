package types

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Indexing a tuple spends one slot. Iteration must account for every
// position before joining, even when we already know one of the elements.
// +link=component://docs/analysis.md#迭代与位置投影
func TestTupleProjection(t *testing.T) {
	number := ir.Type{Intrinsic: ir.Number, Confidence: ir.Exact}
	item := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("item", 0)}, Confidence: ir.Exact}
	pair := TupleOf(number, item)
	if pair.SameType(TupleOf(item, number)) || !pair.SameType(TupleOf(number, item)) {
		t.Fatal("tuple identity lost slot order")
	}
	budget := ir.NewValueGraph(3)
	p := Projection{Charge: budget.Charge}
	got, err := p.Binding(pair, 1)
	if err != nil || !got.SameType(item) || got.Confidence != ir.Constrained || budget.Steps != 1 {
		t.Fatal(got, err, budget.Steps)
	}
	got, err = p.Element(pair)
	var limit *ir.LimitError
	if got.Known() || !errors.As(err, &limit) {
		t.Fatal(got, err)
	}
	if pair.Operands[1].Confidence != ir.Exact || len(pair.Layers) != 0 {
		t.Fatal("mutated original tuple")
	}
}
