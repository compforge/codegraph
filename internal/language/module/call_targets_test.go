package module

import (
	"context"
	"reflect"
	"testing"

	"github.com/compforge/codegraph/internal/semantic"
)

func TestReceiverEvidenceSurvivesEarlierNameMatch(t *testing.T) {
	f := semantic.Facts{Path: "a.ts", Declarations: []semantic.Declaration{
		{Name: "Box", Kind: "class", Parent: -1, Span: semantic.Span{End: 30}},
		{Name: "run", Kind: "method", Parent: 0, Span: semantic.Span{Start: 2, End: 8}},
	}}
	f.Lexical = semantic.NewScopeFacts(30).BeginAnalysis()
	f.Lexical.Add(semantic.Binding{Name: "Box", Target: 0, Span: f.Declarations[0].Span})
	files := map[string]semantic.Facts{f.Path: f}
	build := func(hints []semantic.CallTarget) semantic.Edge {
		t.Helper()
		x := semantic.NewIndex(files)
		if err := x.AddSources(context.Background(), []string{f.Path}); err != nil {
			t.Fatal(err)
		}
		x.Roots[f.Path] = semantic.DocumentRef(f.Path)
		if err := x.AttachDeclarations(context.Background(), []string{f.Path}); err != nil {
			t.Fatal(err)
		}
		g := &semantic.Graph{Index: x, Scope: semantic.NewBuildScope(files, "")}
		if err := g.IndexHierarchy(t.Context()); err != nil {
			t.Fatal(err)
		}
		ns := &NamespaceIndex{Index: x}
		call := semantic.Call{Name: "run", Span: semantic.Span{Start: 10, End: 20}, Targets: hints}
		proofs, err := resolveCallTargets(context.Background(), f, call, g, &semantic.CallSite{Owner: 0}, ns, 10)
		if err != nil || len(proofs) != 2 {
			t.Fatal(proofs, err)
		}
		for _, e := range proofs {
			x.Add(Edge{Source: semantic.DeclarationRef(f.Path, 0), Target: e.Target, Kind: "calls", Path: f.Path, Span: call.Span, Basis: e.Basis, Confidence: e.Confidence})
		}
		for _, e := range x.Edges {
			if e.Kind == "calls" {
				if e.Confidence != semantic.Constrained || len(e.Evidence) != 2 {
					t.Fatal(e)
				}
				return e
			}
		}
		t.Fatal("missing call")
		return semantic.Edge{}
	}
	name := semantic.CallTarget{Name: "run", Kind: "method", Basis: "method_name"}
	typed := semantic.CallTarget{Name: "run", Kind: "method", ReceiverType: "Box", Basis: "receiver_type"}
	a, b := build([]semantic.CallTarget{name, typed}), build([]semantic.CallTarget{typed, name})
	if !reflect.DeepEqual(a, b) {
		t.Fatal(a, b)
	}
}
