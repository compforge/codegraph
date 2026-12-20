package types

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=The callback is the second argument, and the tested element is its
// second parameter. Both positions are independent of the API spelling.
// +link=component://docs/analysis.md#库签名实例化
func TestLibraryCallbackPositions(t *testing.T) {
	budget := ir.NewValueGraph(100)
	item := ir.Type{Intrinsic: ir.String, Confidence: ir.Constrained}
	index := ir.Type{Intrinsic: ir.Number, Confidence: ir.Constrained}
	param := ir.Type{Parameter: ir.TypeParameter{Model: true}, Confidence: ir.Constrained}
	site := ir.SourceLocation{Path: "app", Span: ir.Span{Start: 1, End: 21}}
	callback := ir.Span{Start: 10, End: 20}
	call := LibraryCall{
		Method: ir.LibraryMethod{
			Signature: ir.Signature{Results: []ir.Type{ArrayOf(param)}},
			Callback:  ir.LibraryCallback{Argument: 1, Parameters: []ir.Type{index, param}, ElementParameter: 1, Transform: ir.MapElements},
		},
		Receiver: ArrayOf(item), Site: site, Arguments: []ir.Span{{Start: 3, End: 4}, callback},
	}
	p := Projection{Charge: budget.Charge, CallbackSignature: func(key ir.ExpressionKey) (ir.Type, error) {
		if key.Path != site.Path || key.Span != callback {
			t.Fatalf("read callback at %v", key)
		}
		return ir.Type{Structural: key, Confidence: ir.Constrained}, nil
	}, Result: func(fn ir.Type) (ir.Type, error) {
		if fn.Structural.Span != callback {
			t.Fatalf("unexpected callback: %+v", fn)
		}
		return index, nil
	}}
	if call.CallbackType(0).Known() {
		t.Fatal("non-callback argument received context")
	}
	typ, err := p.Argument(call.CallbackType(1), 1)
	if err != nil || !typ.SameType(item) {
		t.Fatal(typ, err)
	}
	p.Read = func(key ir.ExpressionKey) (ir.Type, error) {
		if key.Role != ir.TypeArgument || key.Span != site.Span {
			t.Fatalf("unexpected read %v", key)
		}
		return call.InferArgument(p, key.Slot)
	}
	e := Evaluation{Projection: p}
	got, err := call.Result(&e, nil)
	if err != nil || !got.SameType(ArrayOf(index)) {
		t.Fatal(got, err)
	}
	missing := call
	missing.Arguments, missing.Explicit = call.Arguments[:1], true
	if result, err := missing.Result(&e, nil); err != nil || result.Known() {
		t.Fatal("an explicit type cannot supply a missing callback", result, err)
	}
	call.Receiver = ArrayOf(Join([]ir.Type{item, index}))
	call.Method.Callback.Transform = ir.RefineElement
	narrow := func(at ir.SourceLocation, slot int) (ir.Type, error) {
		if at.Path != site.Path || at.Span != callback || slot != 1 {
			t.Fatalf("tested %v slot %d", at, slot)
		}
		return index, nil
	}
	got, err = call.Result(&e, narrow)
	if err != nil || !got.SameType(ArrayOf(index)) {
		t.Fatal(got, err)
	}
	call.Arguments = call.Arguments[:1]
	got, err = call.Result(&e, nil)
	if err != nil || !got.SameType(call.Receiver) {
		t.Fatal("missing predicate changed element", got, err)
	}
}

// +case=A required seed can precede the callback. An optional seed may
// consume the receiver only under the declared protocol and only if absent.
// +link=component://docs/analysis.md#库签名实例化
func TestLibraryStateSource(t *testing.T) {
	budget := ir.NewValueGraph(100)
	item := ir.Type{Intrinsic: ir.String, Confidence: ir.Constrained}
	seed := ir.Type{Intrinsic: ir.Number, Confidence: ir.Constrained}
	param := ir.Type{Parameter: ir.TypeParameter{Model: true}, Confidence: ir.Constrained}
	state := ir.IterationState{InitialArgument: 0, Parameter: 1}
	initial := ir.Span{Start: 3, End: 4}
	call := LibraryCall{
		Method: ir.LibraryMethod{
			Signature: ir.Signature{Results: []ir.Type{param}},
			Callback:  ir.LibraryCallback{Argument: 1, Parameters: []ir.Type{param, {}}, State: &state},
		},
		Receiver: ArrayOf(item), Site: ir.SourceLocation{Path: "app", Span: ir.Span{Start: 1, End: 20}},
		Arguments: []ir.Span{initial, {Start: 5, End: 19}},
	}
	p := Projection{Charge: budget.Charge}
	p.Read = func(key ir.ExpressionKey) (ir.Type, error) {
		if key.Role == ir.TypeArgument && key.Span == call.Site.Span {
			return call.InferArgument(p, key.Slot)
		}
		if key.Span == initial {
			return seed, nil
		}
		return ir.Type{}, nil
	}
	cb := call.CallbackType(1)
	for i, want := range []ir.Type{item, seed} {
		got, err := p.Argument(cb, i)
		if err != nil || !got.SameType(want) {
			t.Fatalf("slot %d got %v, err %v", i, got, err)
		}
	}
	got, err := call.Result(&Evaluation{Projection: p}, nil)
	if err != nil || !got.SameType(seed) || call.Method.Callback.Parameters[1].Known() {
		t.Fatal("state binding escaped its application", got, err)
	}
	state.InitialArgument = 2
	for _, tc := range []struct {
		mode   ir.IterationMode
		spread bool
		want   ir.Type
	}{
		{0, false, ir.Type{}},
		{ir.AsyncIteration, false, ir.Type{}},
		{ir.SyncIteration, true, ir.Type{}},
		{ir.SyncIteration, false, item},
	} {
		state.WhenOmitted, call.Spread = tc.mode, tc.spread
		got, err := call.InferArgument(p, 0)
		if err != nil || !got.SameType(tc.want) {
			t.Fatalf("mode %d spread %t got %v, err %v", tc.mode, tc.spread, got, err)
		}
	}
}

// +case=Reading a fixed tuple slot must not depend on the inferred slot.
// +link=component://docs/analysis.md#库签名实例化
func TestLibraryResultSlotDemand(t *testing.T) {
	budget := ir.NewValueGraph(100)
	text := ir.Type{Intrinsic: ir.String, Confidence: ir.Constrained}
	param := ir.Type{Parameter: ir.TypeParameter{Model: true}, Confidence: ir.Constrained}
	site := ir.SourceLocation{Path: "app", Span: ir.Span{Start: 1, End: 21}}
	call := LibraryCall{
		Method: ir.LibraryMethod{Signature: ir.Signature{
			Results:              []ir.Type{ArrayOf(TupleOf(text, param))},
			InferenceConstraints: ir.SlotConstraints{0: {{Argument: 0}}},
		}},
		Site: site, Arguments: []ir.Span{{Start: 9, End: 20}},
	}
	reads := 0
	e := Evaluation{Projection: Projection{Charge: budget.Charge, Read: func(key ir.ExpressionKey) (ir.Type, error) {
		if key != (ir.ExpressionKey{Path: site.Path, Span: site.Span, Role: ir.TypeArgument}) {
			t.Fatalf("unexpected argument %v", key)
		}
		reads++
		return ir.Type{}, nil
	}}}
	result, err := call.Result(&e, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := ArrayElement(result)
	if key, err := e.Index(entry, 0); err != nil || !key.SameType(text) || reads != 0 {
		t.Fatalf("key %v, reads %d, err %v", key, reads, err)
	}
	if value, err := e.Index(entry, 1); err != nil || value.Known() || reads != 1 {
		t.Fatalf("value %v, reads %d, err %v", value, reads, err)
	}
}
