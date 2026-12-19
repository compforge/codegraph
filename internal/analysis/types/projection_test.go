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

// +case=Collecting the remaining parameters must not publish temporary
// unknown elements. An indexed read asks for exactly one source slot.
// +link=component://docs/analysis.md#形参位置与剩余参数
func TestParameterSuffix(t *testing.T) {
	budget := ir.NewValueGraph(30)
	item := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Confidence: ir.Exact}
	app := ir.SourceLocation{Path: "api", Span: ir.Span{Start: 1, End: 9}}
	fixed := ir.Type{Intrinsic: ir.Tuple, TypeReference: ir.TypeReference{Application: app}, Confidence: ir.Exact}
	tail := ArrayOf(item)
	params := ParameterList{Fixed: fixed, Rest: &tail}
	reads := 0
	e := Evaluation{Projection: Projection{
		Charge: budget.Charge,
		Arity:  func(ir.SourceLocation) int { return 2 },
		Read: func(key ir.ExpressionKey) (ir.Type, error) {
			reads++
			if key.Path != app.Path || key.Span != app.Span || key.Slot != 1 || key.Role != ir.TypeArgument {
				t.Fatalf("unrelated read: %+v", key)
			}
			return item, nil
		},
	}}
	view, err := e.ParameterSuffix(params, 1)
	if err != nil || !view.Known() || reads != 0 {
		t.Fatalf("suffix: %+v, %v, %d reads", view, err, reads)
	}
	other, err := e.ParameterSuffix(params, 0)
	if err != nil || other.SameType(view) {
		t.Fatal("lost start position", err)
	}
	again, err := e.ParameterSuffix(params, 1)
	if err != nil || !again.SameType(view) {
		t.Fatal("unstable tuple identity", err)
	}
	if got, err := e.Index(view, 99); err != nil || !got.SameType(item) || reads != 0 {
		t.Fatal(got, err, reads)
	}
	if got, err := e.Index(view, 0); err != nil || !got.SameType(item) || reads != 1 {
		t.Fatal(got, err, reads)
	}
	if got, err := e.Yield(view, ir.SyncIteration); err != nil || !got.SameType(item) || reads != 2 {
		t.Fatal(got, err, reads)
	}
	limited := ir.NewValueGraph(1)
	e.Charge = limited.Charge
	var limit *ir.LimitError
	if got, err := e.Index(view, 0); got.Known() || !errors.As(err, &limit) || limit.Resource != "TypeSteps" || reads != 2 {
		t.Fatal(got, err, reads)
	}
}

// +case=A collected element template applies after awaiting a single position.
// +link=component://docs/analysis.md#迭代与位置投影
func TestCollectedElement(t *testing.T) {
	budget := ir.NewValueGraph(100)
	p := Projection{Charge: budget.Charge}
	template := ir.Type{Parameter: ir.TypeParameter{Model: true}, Layers: []ir.TypeLayer{ir.ArrayLayer}, Confidence: ir.Constrained}
	item := ir.Type{Intrinsic: ir.String, Confidence: ir.Exact}
	pending := item
	pending.Layers = []ir.TypeLayer{ir.PromiseLayer}
	pair := TupleOf(ir.Type{}, pending)
	mode := ir.SyncIteration | ir.AwaitYield
	view, err := p.Collect(pair, mode, &template)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := p.Collect(pair, mode, nil)
	if err != nil || view.SameType(plain) {
		t.Fatal("element template lost", err)
	}
	if got, err := p.Index(view, 1); err != nil || !got.SameType(ArrayOf(item)) {
		t.Fatal(got, err)
	}
	if got, err := p.Index(view, 0); err != nil || got.Known() {
		t.Fatal(got, err)
	}
	if got, err := p.Collect(ArrayOf(pending), mode, &template); err != nil || !got.SameType(ArrayOf(ArrayOf(item))) {
		t.Fatal(got, err)
	}
}

// +case=Tuple collection keeps its element transform through slicing and
// budget exhaustion never publishes a partially projected slot.
// +link=component://docs/analysis.md#迭代与位置投影
func TestCollectionView(t *testing.T) {
	item := ir.Type{Intrinsic: ir.String, Confidence: ir.Exact}
	promise := item
	promise.Layers = []ir.TypeLayer{ir.PromiseLayer, ir.PromiseLayer}
	pair := TupleOf(ir.Type{}, promise)
	budget := ir.NewValueGraph(10)
	e := Evaluation{Projection: Projection{Charge: budget.Charge}}
	collected, err := e.Collect(pair, ir.SyncIteration|ir.AwaitYield, nil)
	if err != nil || !collected.Known() || collected.SameType(pair) {
		t.Fatal(collected, err)
	}
	plain := collected
	plain.TupleView = &ir.TupleView{Tail: pair}
	if plain.SameType(collected) {
		t.Fatal("lost tuple element transform")
	}
	tail, err := e.BindingSuffix(collected, 1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Index(tail, 0)
	if err != nil || !got.SameType(item) || got.Confidence != ir.Constrained || !pair.Operands[1].SameType(promise) {
		t.Fatal(got, err)
	}
	if first, err := e.Index(collected, 0); err != nil || first.Known() {
		t.Fatal(first, err)
	}
	budget = ir.NewValueGraph(1)
	e.Charge = budget.Charge
	got, err = e.Index(collected, 1)
	var limit *ir.LimitError
	if got.Known() || !errors.As(err, &limit) || limit.Resource != "TypeSteps" {
		t.Fatal(got, err)
	}
}
