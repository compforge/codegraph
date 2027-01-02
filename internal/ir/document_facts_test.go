package ir

import (
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// +case=An outline and two solves share an extraction. Finishing one solve
// preserves the other solve's operands and the completed import evidence.
// +link=component://docs/ir/README.md#事实的生命周期
func TestDocumentFlowOwnership(t *testing.T) {
	const path = "app.ts"
	at := Span{Start: 2, End: 3}
	input := Facts{
		Path: path, Source: []byte("a.f()"),
		References:      []Reference{{Name: "f", Span: at}},
		Calls:           []Call{{Name: "f", CalleeReference: 1}},
		MemberReceivers: map[Span]Span{at: {End: 1}},
		StructuredFlow:  StructuredFlow{{}},
		Lexical:         &SymbolTable{},
		Values:          &ValueFlow{Values: map[Span]ValueExpr{at: {Name: "f"}}},
		Predeclared:     &PredeclaredNames{},
	}
	outline := input.ForAnalysis(AnalysisPlan{StructureOnly: true})
	if outline.StructuredFlow != nil || outline.MemberReceivers != nil || outline.Values != nil || outline.Predeclared != nil {
		t.Fatal("outline retained binding or flow inputs")
	}

	source := NewSources(NewAnalysisScope(map[string]Facts{path: input, "lib.ts": {Path: "lib.ts"}}))
	key := EdgeKey{Source: DocumentRef(path), Target: DocumentRef("lib.ts"), Kind: pkg.Imports}
	id := source.AddEvidence(key, Evidence{Confidence: Exact, Basis: "module"})
	prepare := func() *Graph {
		g := source.ForkSources()
		g.Plan = AnalysisPlan{DemandDriven: true}
		g.BeginAnalysis(Limits{})
		g.ReleaseStructuredFlow([]string{path})
		if g.Files[path].StructuredFlow != nil || g.Files[path].Lexical == nil || g.Files[path].Values == nil {
			t.Fatal("definition pass released later inputs")
		}
		g.ReleaseLexical(path)
		if g.Scope.Files[path].Lexical != nil || g.Files[path].MemberReceivers[at].End != 1 {
			t.Fatal("lexical release changed receiver evidence")
		}
		g.FinishPreparation()
		return g
	}
	first, second := prepare(), prepare()
	if f := first.Files[path]; f.Values == nil || f.Values == input.Values || f.StructuredFlow != nil || f.MemberReceivers != nil {
		t.Fatal("dispatch needs its own projection of the value flow")
	}
	first.Resolution.flows.Release()
	first.FinishResolution()
	if first.Files[path].Values != nil || first.Scope.Files[path].Values != nil {
		t.Fatal("completed solve retained operands")
	}
	if v := second.Files[path].Values; v == nil || v.Values[at].Name != "f" || source.Files[path].Values != input.Values ||
		source.Files[path].Lexical != input.Lexical || len(source.Files[path].StructuredFlow) != 1 || source.Files[path].MemberReceivers[at].End != 1 {
		t.Fatal("release affected another reader")
	}
	f := first.Files[path]
	if len(f.Calls) != 1 || f.Calls[0].CalleeReference != 1 || len(f.References) != 1 || f.References[0].Name != "f" {
		t.Fatal("call and reference ordinals changed")
	}
	e := first.Edges[id]
	if e.Level != graph.O1 || graph.EvaluateLevel(e, graph.GapContext{Through: graph.O1}) != graph.O1 {
		t.Fatal("releasing operands changed import completeness")
	}
}
