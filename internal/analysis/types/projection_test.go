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
	got, err = p.Yield(pair, ir.SyncIteration)
	var limit *ir.LimitError
	if got.Known() || !errors.As(err, &limit) {
		t.Fatal(got, err)
	}
	if pair.Operands[1].Confidence != ir.Exact || len(pair.Layers) != 0 {
		t.Fatal("mutated original tuple")
	}
}

// +case=Asynchronous advancement, synchronous fallback and awaiting a
// yielded promise are independent choices made by the consumer.
// +link=component://docs/analysis.md#迭代与位置投影
func TestIterationMode(t *testing.T) {
	budget := ir.NewValueGraph(20)
	p := Projection{Charge: budget.Charge}
	item := ir.Type{Intrinsic: ir.Number, Confidence: ir.Constrained}
	promise := item
	promise.Layers = []ir.TypeLayer{ir.PromiseLayer}
	stream := item
	stream.Layers = []ir.TypeLayer{ir.AsyncIterableLayer, ir.PromiseLayer}
	for _, tc := range []struct {
		source ir.Type
		mode   ir.IterationMode
		want   ir.Type
	}{
		{stream, ir.AsyncIteration, promise},
		{stream, ir.AsyncIteration | ir.AwaitYield, item},
		{stream, ir.SyncIteration, ir.Type{}},
		{ArrayOf(item), ir.AsyncIteration, ir.Type{}},
		{ArrayOf(promise), ir.SyncIteration, promise},
		{ArrayOf(promise), ir.SyncIteration | ir.AsyncIteration | ir.AwaitYield, item},
	} {
		got, err := p.Yield(tc.source, tc.mode)
		if err != nil || !got.SameType(tc.want) {
			t.Fatalf("mode %d on %v yielded %v, want %v, err %v", tc.mode, tc.source, got, tc.want, err)
		}
	}
}
