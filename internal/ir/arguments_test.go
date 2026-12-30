package ir

import (
	"errors"
	"testing"
)

// +case=Two named parameters share the same two observed sites. A gap
// between them keeps its ordinal, and a missing actual stays unknown.
// +link=component://docs/compiler/analysis.md#跨函数值流
func TestArgumentSources(t *testing.T) {
	target := DeclarationRef("api", 0)
	params := []Span{{Start: 1, End: 2}, {}, {Start: 3, End: 4}}
	left, right := SourceLocation{Path: "api", Span: params[0]}, SourceLocation{Path: "api", Span: params[2]}
	first := SourceLocation{Path: "app", Span: Span{Start: 1, End: 8}}
	second := SourceLocation{Path: "app", Span: Span{Start: 10, End: 14}}
	value := Span{Start: 6, End: 7}
	v := &ValueFlow{Arguments: map[Span][]Span{first.Span: {{Start: 2, End: 3}, {}, value}}}
	g := NewGraph(NewAnalysisScope(map[string]Facts{"app": {Values: v}}), Limits{})
	index := &g.Resolution.Arguments
	if err := g.BindArguments(target, first, params, 1); !errors.Is(err, ErrEvidenceLimit) || !index.Empty() || g.ProofCount() != 0 {
		t.Fatalf("failed call retained facts: %v", err)
	}
	if err := g.BindArguments(target, first, params, 2); err != nil {
		t.Fatal(err)
	}
	if err := g.BindArguments(target, second, params, 3); !errors.Is(err, ErrEvidenceLimit) || index.Lookup(left).Len() != 1 || g.ProofCount() != 2 {
		t.Fatalf("partial second call: %v", err)
	}
	if err := g.BindArguments(target, second, params, 4); err != nil {
		t.Fatal(err)
	}
	a, b := index.Lookup(left), index.Lookup(right)
	if a.Len() != 2 || b.Len() != 2 || a.callers != b.callers || len(index.parameters) != 2 || g.ProofCount() != 4 {
		t.Fatalf("unexpected index: %+v", index)
	}
	if a.At(0).Slot != 0 || b.At(0).Slot != 2 || b.At(0).Operand(g).Span != value || b.At(1).Operand(g).End != 0 {
		t.Fatal("slot order or missing operand lost")
	}
	// Reading an operand must observe the graph, not a copy in the index.
	delete(v.Arguments, first.Span)
	if b.At(0).Operand(g).End != 0 {
		t.Fatal("retained a stale operand")
	}
	g.FinishResolution()
	if !index.Empty() || index.callers != nil {
		t.Fatal("retained callers after dispatch")
	}
}
