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
		ns := &NamespaceIndex{Index: x}
		call := ir.Call{Name: "run", Span: ir.Span{Start: 10, End: 20}, Targets: hints}
		proofs, err := resolveCallTargets(context.Background(), f, call, g, &ir.CallSite{Owner: 0}, ns, 10)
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
