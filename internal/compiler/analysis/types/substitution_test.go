package types

import (
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=Nested substitutions consume only the selected slots. A failed
// evaluation cannot mutate the template shared with the next caller.
// +link=component://docs/compiler/analysis.md#泛型实例化
func TestSubstitution(t *testing.T) {
	outer := ir.SourceLocation{Path: "api"}
	inner := ir.SourceLocation{Path: "lib"}
	frames := ir.TypeMapper{
		{Owner: inner, TypeReference: ir.TypeReference{Application: ir.SourceLocation{Path: "api"}}},
		{Owner: outer, TypeReference: ir.TypeReference{Application: ir.SourceLocation{Path: "app"}}},
	}
	template := ir.Type{Parameter: ir.TypeParameter{Owner: inner, Slot: 1}, Layers: []ir.TypeLayer{ir.PromiseLayer}, Confidence: ir.Exact}
	var reads []ir.ExpressionKey
	read := func(k ir.ExpressionKey) (ir.Type, error) {
		reads = append(reads, k)
		if k.Path == "api" {
			return ir.Type{Parameter: ir.TypeParameter{Owner: outer}, Layers: []ir.TypeLayer{ir.ArrayLayer}, Confidence: ir.Exact}, nil
		}
		return ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Confidence: ir.Exact}, nil
	}
	budget := ir.NewValueGraph(3)
	_, err := Substitute(template, frames, read, budget.Charge)
	var limit *ir.LimitError
	if !errors.As(err, &limit) || limit.Resource != "TypeSteps" {
		t.Fatal(err)
	}
	reads = nil
	budget = ir.NewValueGraph(32)
	result, err := Substitute(template, frames, read, budget.Charge)
	expected := []ir.ExpressionKey{{Path: "api", Role: ir.TypeArgument, Slot: 1}, {Path: "app", Role: ir.TypeArgument}}
	if err != nil || !slices.Equal(reads, expected) || result.Symbol.Anchor.Path != "model" || result.Confidence != ir.Constrained || !slices.Equal(result.Layers, []ir.TypeLayer{ir.PromiseLayer, ir.ArrayLayer}) {
		t.Fatal(result, reads, err)
	}
	if template.Parameter.Owner != inner || len(template.Layers) != 1 {
		t.Fatal(template)
	}
	reads = nil
	box := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("lib", 0)}, TypeReference: ir.TypeReference{Application: inner}}
	a, err := Substitute(box, frames, read, budget.Charge)
	if err != nil || len(reads) != 0 || a.SameType(box) || len(box.Bindings) != 0 {
		t.Fatal(a, reads, err)
	}
}

// +case=Instantiating a default can read the explicit prefix but cannot
// widen its scope on retry or mutate the caller's substitution.
// +link=component://docs/compiler/analysis.md#泛型默认实参
func TestDefaultArgument(t *testing.T) {
	owner := ir.SourceLocation{Path: "lib", Span: ir.Span{Start: 1, End: 2}}
	frame := ir.Substitution{Owner: owner, Defaults: &ir.DefaultRange{First: 1, End: 3}, TypeReference: ir.TypeReference{Application: ir.SourceLocation{Path: "app"}}}
	item := ir.Type{Intrinsic: ir.String, Confidence: ir.Exact}
	param := func(slot int) ir.Type {
		return ir.Type{Parameter: ir.TypeParameter{Owner: owner, Slot: slot}, Confidence: ir.Exact}
	}
	template := param(2)
	read := func(k ir.ExpressionKey) (ir.Type, error) {
		switch k {
		case param(2).Parameter.DefaultKey():
			return param(1), nil
		case param(1).Parameter.DefaultKey():
			return param(0), nil
		case ir.ExpressionKey{Path: "app", Role: ir.TypeArgument}:
			return item, nil
		default:
			t.Fatalf("unexpected dependency %+v", k)
			return ir.Type{}, nil
		}
	}
	limited := ir.NewValueGraph(3)
	var limit *ir.LimitError
	if got, err := Substitute(template, ir.TypeMapper{frame}, read, limited.Charge); got.Known() || !errors.As(err, &limit) || limit.Resource != "TypeSteps" {
		t.Fatal(got, err)
	}
	full := ir.NewValueGraph(40)
	got, err := Substitute(template, ir.TypeMapper{frame}, read, full.Charge)
	if err != nil || !got.SameType(item) || got.Confidence != ir.Constrained || frame.Defaults.End != 3 {
		t.Fatal(got, err, frame)
	}
}
