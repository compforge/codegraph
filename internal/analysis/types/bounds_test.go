package types

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Resolving one member scope leaves the symbolic type available to other uses.
// +link=component://docs/analysis.md#泛型上界与成员查找
func TestApparentTypeBounds(t *testing.T) {
	param := ir.Type{Parameter: ir.TypeParameter{Owner: ir.SourceLocation{Path: "lib"}}, Confidence: ir.Exact}
	item := ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model", 0)}, Confidence: ir.Exact}
	read := func(key ir.ExpressionKey) (ir.TypeSet, bool) {
		if key != param.Parameter.BoundKey() {
			t.Fatalf("unexpected input %+v", key)
		}
		return ir.TypeSet{item}, true
	}
	graph := ir.NewValueGraph(0)
	array := ArrayOf(param)
	if got, err := ApparentType(array, read, graph.Charge); err != nil || !got.SameType(array) || graph.Steps != 0 {
		t.Fatalf("array: %+v, %v", got, err)
	}
	compound := Compose(ir.Intersection, []ir.Type{param, item})
	got, err := ApparentType(compound, read, graph.Charge)
	if err != nil || got.Compound == nil || !got.Compound.Parts[0].SameType(item) || got.Compound.Parts[0].Confidence != ir.Constrained || !compound.Compound.Parts[0].SameType(param) {
		t.Fatalf("compound: %+v, %v", got, err)
	}
	limited := ir.NewValueGraph(2)
	var limit *ir.LimitError
	if got, err := ApparentType(compound, read, limited.Charge); !errors.As(err, &limit) || got.Known() {
		t.Fatalf("over budget: %+v, %v", got, err)
	}
}
