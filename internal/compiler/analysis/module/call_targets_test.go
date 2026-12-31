package module

import (
	"context"
	"reflect"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/analysis/modulecall"
	"github.com/compforge/codegraph/internal/ir"
)

// +case=Binding the callee excludes only the spelling-based hint, leaving
// the full proof budget available for a typed receiver in either order.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func TestReceiverEvidenceSurvivesEarlierNameMatch(t *testing.T) {
	f := ir.Facts{Path: "a.ts", Declarations: []ir.Declaration{
		{Name: "Box", Kind: "class", Parent: -1, Span: ir.Span{End: 30}},
		{Name: "run", Kind: "method", Parent: 0, Span: ir.Span{Start: 2, End: 8}},
	}}
	f.Lexical = ir.NewScopeFacts(30).BeginAnalysis()
	f.Lexical.Add(ir.Binding{Name: "Box", Target: 0, Span: f.Declarations[0].Span})
	files := map[string]ir.Facts{f.Path: f}
	build := func(hints []ir.CallTarget, callee *ir.ReferenceBinding, want int) ir.Edge {
		t.Helper()
		x := ir.NewSources(ir.NewAnalysisScope(files)).Index
		if err := x.DeclareSources(context.Background(), []string{f.Path}); err != nil {
			t.Fatal(err)
		}
		x.Roots[f.Path] = ir.DocumentRef(f.Path)
		if err := x.AttachDeclarations(context.Background(), []string{f.Path}); err != nil {
			t.Fatal(err)
		}
		g := &ir.Graph{Result: ir.Result{Index: x}, Scope: ir.NewAnalysisScope(files)}
		if err := g.IndexHierarchy(t.Context()); err != nil {
			t.Fatal(err)
		}
		call := ir.Call{Name: "run", Span: ir.Span{Start: 10, End: 20}, Targets: hints}
		f.Calls = []ir.Call{call}
		g.Scope.Files[f.Path] = f
		g.Calls = map[string][]ir.CallSite{f.Path: {{Owner: 0, Callee: callee}}}
		if err := (Rules{}).PrepareCalls(t.Context(), g, []string{f.Path}, 10); err != nil {
			t.Fatal(err)
		}
		err := modulecall.Resolve(t.Context(), g, []string{f.Path}, want)
		proofs := g.Calls[f.Path][0].Targets
		if err != nil || len(proofs) != want {
			t.Fatal(proofs, err)
		}
		for _, e := range proofs {
			x.Add(Edge{Edge: ir.DeclarationRef(f.Path, 0).To(e.Target), RelationKind: "calls", Path: f.Path, Span: call.Span, Basis: e.Basis, Confidence: e.Confidence})
		}
		for _, e := range x.Edges {
			if e.RelationKind == "calls" {
				if e.Confidence != ir.Constrained || len(e.Evidence) != want {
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
	bound := &ir.ReferenceBinding{State: ir.Candidates, Targets: []ir.BindingTarget{{Ref: ir.DeclarationRef(f.Path, 1), Confidence: ir.Constrained}}}
	for _, tc := range []struct {
		callee *ir.ReferenceBinding
		want   int
	}{{nil, 2}, {bound, 1}} {
		a := build([]ir.CallTarget{name, typed}, tc.callee, tc.want)
		b := build([]ir.CallTarget{typed, name}, tc.callee, tc.want)
		if !reflect.DeepEqual(a, b) {
			t.Fatal(a, b)
		}
	}
}

// +case=Selected methods on every union branch already establish the call.
// Traversing the stored-value path as well would exceed the flow allowance.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func TestDirectCallSelectionBudget(t *testing.T) {
	name := ir.Span{Start: 2, End: 5}
	f := ir.Facts{Path: "a.ts", Calls: []ir.Call{{Name: "run", NameSpan: name, Receiver: "x", Targets: []ir.CallTarget{{Kind: "method"}}}},
		Declarations: []ir.Declaration{{Kind: "method", Name: "run"}, {Kind: "method", Name: "run"}}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{FlowSteps: 1})
	g.Calls[f.Path] = []ir.CallSite{{Owner: -1}}
	s := ir.Selection{Known: true}
	for i := range f.Declarations {
		m := ir.MethodTarget{BindingTarget: ir.BindingTarget{Ref: ir.DeclarationRef(f.Path, i), Confidence: ir.Exact}}
		s.Parts = append(s.Parts, ir.Selection{Known: true, Members: []ir.MethodTarget{m}})
	}
	g.Selections[ir.SourceLocation{Path: f.Path, Span: name}] = s
	if err := modulecall.Resolve(t.Context(), g, g.Scope.Names, 2); err != nil {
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

// +case=Two namespace routes to one class consume lookup capacity before
// deduplication. A known empty selection suppresses that lookup entirely.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func TestDeferredReceiverLookupLimit(t *testing.T) {
	name := ir.Span{Start: 15, End: 18}
	hint := ir.CallTarget{Kind: "method", Name: "run", ReceiverType: "Box", Module: "lib"}
	f := ir.Facts{Path: "use.ts", Lexical: ir.NewScopeFacts(30).BeginAnalysis(), Calls: []ir.Call{{Name: "run", NameSpan: name, Receiver: "box", Targets: []ir.CallTarget{hint}}}}
	f.Lexical.Add(ir.Binding{Name: "lib", Kind: "import", Target: -1, Span: ir.Span{Start: 1, End: 4}})
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{})
	g.Calls[f.Path] = []ir.CallSite{{Owner: -1}}
	g.Index.BoundImports = map[ir.Ref]ir.BoundImport{ir.ImportItemRef(f.Path, 0, 0): {Namespace: &ir.NamespaceImport{Modules: []string{"a.ts", "b.ts"}, Confidence: ir.Exact}}}
	g.Index.Exports = ir.ExportTable{}
	for _, path := range []string{"a.ts", "b.ts"} {
		g.Index.Exports[ir.ExportKey{Path: path, Name: "Box"}] = &ir.ExportBinding{BindingTargets: ir.BindingTargets{Values: []ir.BindingTarget{{Ref: ir.DeclarationRef("model.ts", 0), Confidence: ir.Exact}}}}
	}
	for _, limit := range []int{1, 2} {
		g.Resolution.Inputs.Modules = ir.ModuleCallInputs{}
		if err := (Rules{}).PrepareCalls(t.Context(), g, g.Scope.Names, limit); err != nil {
			t.Fatal(err)
		}
		key, _ := hint.ReceiverName(f.Path, name)
		b := g.Resolution.Inputs.Modules.Names[key]
		if b.LookupWidth != 2 || b.Truncated != (limit == 1) || limit == 2 && len(b.Targets) != 1 {
			t.Fatal(b)
		}
		g.Selections[key.SourceLocation] = ir.Selection{Known: true}
		if err := modulecall.Resolve(t.Context(), g, g.Scope.Names, 1); err != nil {
			t.Fatal(err)
		}
		delete(g.Selections, key.SourceLocation)
		g.Calls[f.Path] = []ir.CallSite{{Owner: -1}}
		if err := modulecall.Resolve(t.Context(), g, g.Scope.Names, 1); err != ir.ErrEdgeLimit {
			t.Fatalf("lookup width lost: %v", err)
		}
	}
}
