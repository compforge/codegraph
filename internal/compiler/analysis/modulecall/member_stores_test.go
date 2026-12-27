package modulecall

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

// +case=Checking selections with different union sizes must reject the
// same charge even when the limit is reached between two sites.
// +link=component://docs/compiler/ir.md#恢复依赖分析
func TestClassChangeSelectionBudget(t *testing.T) {
	g := ir.NewGraph(ir.BuildScope{}, ir.Limits{FlowSteps: 1})
	for i, at := range []ir.SourceLocation{
		{Path: "b.js", Span: Span{Start: 1, End: 2}},
		{Path: "a.js", Span: Span{Start: 2, End: 3}},
		{Path: "a.js", Span: Span{Start: 1, End: 3}},
		{Path: "a.js", Span: Span{Start: 1, End: 2}},
	} {
		g.Selections[at] = ir.Selection{Parts: make([]ir.Selection, 4-i)}
	}
	r := NewResolver(t.Context(), g)
	err := r.indexClassChanges(map[string]map[classWrite]bool{
		"save": {{class: ir.DeclarationRef("a.js", 0)}: true},
	})
	want := ir.LimitError{Resource: "FlowSteps", Used: 1, Adding: 2, Limit: 1}
	var got *ir.LimitError
	if !errors.As(err, &got) || *got != want {
		t.Fatalf("got %v, want %v", err, &want)
	}
}
