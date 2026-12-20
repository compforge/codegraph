package types

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Missing, inconsistent or over-budget evidence cannot publish a partial solution.
// +link=component://docs/analysis.md#泛型实参推导
func TestInferArgumentAgreement(t *testing.T) {
	args := []ir.Span{{Start: 3, End: 4}, {Start: 6, End: 7}}
	constraints := []ir.InferenceConstraint{{Argument: 0}, {Argument: 1}}
	item := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Confidence: ir.Exact}
	other := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 1)}, Confidence: ir.Exact}
	weak := item
	weak.Confidence = ir.Speculative
	for _, tc := range []struct {
		name   string
		second ir.Type
		want   ir.Confidence
	}{
		{"agree", item, ir.Constrained},
		{"weaker", weak, ir.Speculative},
		{"conflict", other, ""},
		{"unknown", ir.Type{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget := ir.NewValueGraph(2)
			read := func(key ir.ExpressionKey) (ir.Type, error) {
				if key.Span == args[0] {
					return item, nil
				}
				return tc.second, nil
			}
			got, err := (Projection{Read: read, Charge: budget.Charge}).InferArgument("app", args, constraints)
			if err != nil || got.Confidence != tc.want || got.Known() != (tc.want != "") || got.Known() && !got.SameType(item) {
				t.Fatal(got, err)
			}
		})
	}

	budget := ir.NewValueGraph(1)
	reads := 0
	got, err := (Projection{Charge: budget.Charge, Read: func(ir.ExpressionKey) (ir.Type, error) {
		reads++
		return item, nil
	}}).InferArgument("app", args, constraints)
	var limit *ir.LimitError
	if !errors.As(err, &limit) || limit.Resource != "TypeSteps" || reads != 1 || got.Known() {
		t.Fatal(got, err, reads)
	}
}

// +case=Only the matching generic constructor and wrapper expose a nested operand.
// +link=component://docs/analysis.md#泛型实参推导
func TestInferArgumentProjection(t *testing.T) {
	box := ir.SymbolID{Anchor: ir.DeclarationRef("api", 0)}
	layers := []ir.TypeLayer{ir.ArrayLayer}
	path := []ir.TypeProjection{{Layers: layers, Symbol: box, Slot: 1}}
	constraints := []ir.InferenceConstraint{{Path: path, Layers: []ir.TypeLayer{ir.PromiseLayer}}}
	app := ir.SourceLocation{Path: "lib", Span: ir.Span{Start: 1, End: 9}}
	actual := ir.Type{Symbol: box, Layers: layers, TypeReference: ir.TypeReference{Application: app}, Confidence: ir.Speculative}
	inner := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Layers: []ir.TypeLayer{ir.PromiseLayer, ir.ArrayLayer}, Confidence: ir.Exact}
	reads := 0
	read := func(k ir.ExpressionKey) (ir.Type, error) {
		if k.Role == ir.ExpressionType {
			return actual, nil
		}
		reads++
		if k != (ir.ExpressionKey{Path: app.Path, Span: app.Span, Role: ir.TypeArgument, Slot: 1}) {
			t.Fatal(k)
		}
		return inner, nil
	}
	infer := func() ir.Type {
		budget := ir.NewValueGraph(8)
		got, err := (Projection{Read: read, Charge: budget.Charge}).InferArgument("app", []ir.Span{{Start: 2, End: 3}}, constraints)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := infer(); got.Symbol != inner.Symbol || got.Confidence != ir.Speculative || len(got.Layers) != 1 || got.Layers[0] != ir.ArrayLayer || len(inner.Layers) != 2 {
		t.Fatal(got, inner)
	}
	actual.Layers = nil
	if got := infer(); got.Known() || reads != 1 {
		t.Fatal(got, reads)
	}
	actual.Layers = layers
	actual.Symbol.Anchor = ir.DeclarationRef("other", 0)
	if got := infer(); got.Known() || reads != 1 {
		t.Fatal(got, reads)
	}
}

// +case=Structural matching consumes the same budget as positional matching.
// A repeated interface projection cannot prove its own type argument.
// +link=component://docs/analysis.md#泛型实参推导
func TestInferArgumentStructuralProjection(t *testing.T) {
	box := ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}
	step := ir.TypeProjection{Symbol: box}
	inputs := []ir.InferenceConstraint{{Path: []ir.TypeProjection{step}}}
	shape := ir.Type{Structural: ir.ExpressionKey{Path: "app", Span: ir.Span{Start: 1, End: 5}}, Confidence: ir.Exact}
	field := ir.TypeProjection{Property: "item"}
	args := []ir.Span{shape.Structural.Span}
	budget := ir.NewValueGraph(32)
	reads := 0
	paths := map[ir.SymbolID]ir.SlotConstraints{box: {0: {{Path: []ir.TypeProjection{field, step}}}}}
	p := Projection{
		Charge:              budget.Charge,
		PropertyConstraints: func(id ir.SymbolID) (ir.SlotConstraints, error) { return paths[id], nil },
		Read:                func(ir.ExpressionKey) (ir.Type, error) { return shape, nil },
		Property: func(site ir.ExpressionKey, base ir.Type, name string) (ir.Type, error) {
			reads++
			if site != shape.Structural || name != "item" || !base.SameType(shape) {
				t.Fatal(site, base, name)
			}
			return shape, nil
		},
	}
	if got, err := p.InferArgument("app", args, inputs); err != nil || got.Known() || reads != 1 {
		t.Fatal(got, err, reads)
	}
	paths[box][0][0].Path = []ir.TypeProjection{field}
	if got, err := p.InferResult(shape.Structural, inputs); err != nil || got.Known() || reads != 1 {
		t.Fatal(got, err, reads)
	}
	// A proven omission skips only this path, preserving its sibling.
	paths[box][0] = append(paths[box][0], ir.InferenceConstraint{Path: []ir.TypeProjection{{Property: "extra", Optional: true}}})
	p.OmittedProperty = func(site ir.ExpressionKey, name string) bool {
		return site == shape.Structural && name == "extra"
	}
	if got, err := p.InferArgument("app", args, inputs); err != nil || !got.SameType(shape) || reads != 2 {
		t.Fatal(got, err, reads)
	}
	budget = ir.NewValueGraph(3)
	p.Charge = budget.Charge
	got, err := p.InferArgument("app", args, inputs)
	var limit *ir.LimitError
	if !errors.As(err, &limit) || limit.Resource != "TypeSteps" || got.Known() || reads != 2 {
		t.Fatal(got, err, reads)
	}
	budget = ir.NewValueGraph(16)
	p.Charge = budget.Charge
	p.Read = func(k ir.ExpressionKey) (ir.Type, error) {
		if k.Role == ir.TypeArgument {
			return ir.Type{}, nil
		}
		return ir.Type{Symbol: box, TypeReference: ir.TypeReference{Application: ir.SourceLocation{Path: "app", Span: args[0]}}, Confidence: ir.Exact}, nil
	}
	if got, err := p.InferArgument("app", args, inputs); err != nil || got.Known() || reads != 2 {
		t.Fatal(got, err, reads)
	}
}
