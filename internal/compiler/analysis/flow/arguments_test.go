package flow

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Only an unambiguous direct call in the right document scope can
// supply an input. Subsequent dispatch proofs cannot seed this same pass.
// +link=component://docs/ir/README.md#反向调用索引
func TestDirectArgumentSources(t *testing.T) {
	name, param := ir.Span{End: 1}, ir.Span{Start: 2, End: 3}
	api := ir.Facts{Path: "api", Declarations: []ir.Declaration{{Kind: "function", NameSpan: name, Parent: -1}},
		Values: &ir.ValueFlow{ParameterSites: map[ir.Span][]ir.Span{name: {param}}}}
	app := ir.Facts{Path: "app", Values: &ir.ValueFlow{}}
	for i := range 4 {
		app.Calls = append(app.Calls, ir.Call{Span: ir.Span{Start: i * 2, End: i*2 + 1}})
	}
	test := ir.Facts{Path: "test", Values: &ir.ValueFlow{}, Calls: app.Calls[:1]}
	scope := ir.NewAnalysisScope(map[string]ir.Facts{"api": api, "app": app, "test": test})
	scope.DocumentTags = map[string][]pkg.Tag{"test": {pkg.TestTag}}
	g := ir.NewGraph(scope, ir.Limits{})
	if err := g.Index.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	target := ir.DeclarationRef("api", 0)
	direct := ir.UseBinding{Target: target, Roles: ir.RoleCall, Evidence: ir.Evidence{Confidence: ir.Exact}}
	indirect := direct
	indirect.Confidence = ir.Speculative
	g.Calls["app"] = []ir.CallSite{
		{Ordinal: 0, Owner: -1, Targets: []ir.UseBinding{direct}},
		{Ordinal: 1, Owner: -1, Targets: []ir.UseBinding{direct, direct}},
		{Ordinal: 2, Owner: -1, Targets: []ir.UseBinding{indirect}},
		{Ordinal: 3, Owner: -1},
	}
	g.Calls["test"] = g.Calls["app"][:1]
	if err := BindArguments(t.Context(), g, scope.Names, 1); err != nil {
		t.Fatal(err)
	}
	g.Calls["app"][3].Targets = []ir.UseBinding{direct}
	sources := g.Resolution.Arguments.Lookup(ir.SourceLocation{Path: "api", Span: param})
	want := ir.SourceLocation{Path: "app", Span: app.Calls[0].Span}
	if sources.Len() != 1 || sources.At(0).Site != want || g.ProofCount() != 1 {
		t.Fatalf("got %d sources and %d proofs", sources.Len(), g.ProofCount())
	}
	if err := g.VerifyCalls(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.Calls["app"][0].Targets = nil
	if err := g.VerifyCalls(t.Context()); err == nil {
		t.Fatal("accepted a caller whose target was removed")
	}
}
