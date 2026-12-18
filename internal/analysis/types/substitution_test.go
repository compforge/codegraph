package types

import (
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Nested substitutions consume only the selected slots. A failed
// evaluation cannot mutate the template shared with the next caller.
// +link=component://docs/analysis.md#泛型实例化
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
