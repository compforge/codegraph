package module

import (
	"context"
	"reflect"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

func TestReceiverEvidenceSurvivesEarlierNameMatch(t *testing.T) {
	f := ir.Facts{Path: "a.ts", Declarations: []ir.Declaration{
		{Name: "Box", Kind: "class", Parent: -1, Span: ir.Span{End: 30}},
		{Name: "run", Kind: "method", Parent: 0, Span: ir.Span{Start: 2, End: 8}},
	}}
	f.Lexical = ir.NewScopeFacts(30).BeginAnalysis()
	f.Lexical.Add(ir.Binding{Name: "Box", Target: 0, Span: f.Declarations[0].Span})
	files := map[string]ir.Facts{f.Path: f}
	build := func(hints []ir.CallTarget) ir.Edge {
		t.Helper()
		x := ir.NewIndex(files)
		if err := x.AddSources(context.Background(), []string{f.Path}); err != nil {
			t.Fatal(err)
		}
		x.Roots[f.Path] = ir.DocumentRef(f.Path)
		if err := x.AttachDeclarations(context.Background(), []string{f.Path}); err != nil {
			t.Fatal(err)
		}
		g := &ir.Graph{Index: x, Scope: ir.NewBuildScope(files, "")}
		if err := g.IndexHierarchy(t.Context()); err != nil {
			t.Fatal(err)
		}
		call := ir.Call{Name: "run", Span: ir.Span{Start: 10, End: 20}, Targets: hints}
		f.Calls = []ir.Call{call}
		g.Scope.Files[f.Path] = f
		g.Calls = map[string][]ir.CallSite{f.Path: {{Owner: 0}}}
		err := (Rules{}).Calls(t.Context(), g, []string{f.Path}, 10)
		proofs := g.Calls[f.Path][0].Targets
		if err != nil || len(proofs) != 2 {
			t.Fatal(proofs, err)
		}
		for _, e := range proofs {
			x.Add(Edge{Source: ir.DeclarationRef(f.Path, 0), Target: e.Target, Kind: "calls", Path: f.Path, Span: call.Span, Basis: e.Basis, Confidence: e.Confidence})
		}
		for _, e := range x.Edges {
			if e.Kind == "calls" {
				if e.Confidence != ir.Constrained || len(e.Evidence) != 2 {
					t.Fatal(e)
				}
				return e
			}
		}
		t.Fatal("missing call")
		return ir.Edge{}
	}
	name := ir.CallTarget{Name: "run", Kind: "method", Basis: "method_name"}
	typed := ir.CallTarget{Name: "run", Kind: "method", ReceiverType: "Box", Basis: "receiver_type"}
	a, b := build([]ir.CallTarget{name, typed}), build([]ir.CallTarget{typed, name})
	if !reflect.DeepEqual(a, b) {
		t.Fatal(a, b)
	}
}

// +case=Selected methods on every union branch already establish the call.
// Traversing the stored-value path as well would exceed the flow allowance.
// +link=component://docs/pass.md#调用解析的证据
func TestDirectCallSelectionBudget(t *testing.T) {
	name := ir.Span{Start: 2, End: 5}
	f := ir.Facts{Path: "a.ts", Calls: []ir.Call{{Name: "run", NameSpan: name, Receiver: "x", Targets: []ir.CallTarget{{Kind: "method"}}}},
		Declarations: []ir.Declaration{{Kind: "method", Name: "run"}, {Kind: "method", Name: "run"}}}
	g := ir.NewGraph(ir.NewBuildScope(map[string]ir.Facts{f.Path: f}, ""), ir.Limits{FlowSteps: 1})
	g.Calls[f.Path] = []ir.CallSite{{Owner: -1}}
	s := ir.Selection{Known: true}
	for i := range f.Declarations {
		m := ir.MethodTarget{BindingTarget: ir.BindingTarget{Ref: ir.DeclarationRef(f.Path, i), Confidence: ir.Exact}}
		s.Parts = append(s.Parts, ir.Selection{Known: true, Members: []ir.MethodTarget{m}})
	}
	g.Selections[ir.SourceLocation{Path: f.Path, Span: name}] = s
	if err := (Rules{}).Calls(t.Context(), g, g.Scope.Names, 2); err != nil {
		t.Fatal(err)
	}
	site := g.Calls[f.Path][0]
	if len(site.Targets) != 2 || g.FlowSteps != 0 || g.ProofCount() != 2 {
		t.Fatal(site, g.FlowSteps, g.ProofCount())
	}
	for i, p := range site.Targets {
		if p.Target != ir.DeclarationRef(f.Path, i) || p.Basis != "receiver_binding" || p.Confidence != ir.Constrained {
			t.Fatal(p)
		}
	}
}
