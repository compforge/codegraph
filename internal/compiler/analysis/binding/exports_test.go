package binding

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=A diamond with a back edge and multiple strengths converges independently of registration order.
// +link=component://docs/compiler/README.md
func TestLinkExportRoutes(t *testing.T) {
	api := ir.ExportKey{Path: "api", Name: "load"}
	source := ir.ExportKey{Path: "lib", Name: "fetch"}
	impl := ir.DeclarationRef("lib", 0)
	item := ir.ExportItemRef("lib", 0)
	rules := []ir.ExportRule{
		{Key: source, Item: item, Declaration: impl, Space: ir.ValueSpace},
		{Key: api, From: source, Confidence: ir.Constrained},
		{Key: api, Item: ir.ExportItemRef("api", 0)},
		{Key: ir.ExportKey{Path: "mid", Name: "load"}, From: source, Confidence: ir.Exact},
		{Key: api, From: ir.ExportKey{Path: "mid", Name: "load"}, Confidence: ir.Exact},
		{Key: ir.ExportKey{Path: "a", Wildcard: true}, From: ir.ExportKey{Path: "api", Wildcard: true}, Confidence: ir.Exact},
		{Key: ir.ExportKey{Path: "b", Wildcard: true}, From: ir.ExportKey{Path: "a", Wildcard: true}, Confidence: ir.Exact},
		{Key: ir.ExportKey{Path: "a", Wildcard: true}, From: ir.ExportKey{Path: "b", Wildcard: true}, Confidence: ir.Exact},
		{Key: ir.ExportKey{Path: "types", Wildcard: true}, From: ir.ExportKey{Path: "b", Wildcard: true}, Confidence: ir.Exact, TypeOnly: true},
	}
	for _, reverse := range []bool{false, true} {
		g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
		if reverse {
			slices.Reverse(rules)
		}
		for _, rule := range rules {
			if err := g.AddExport(rule, 50); err != nil {
				t.Fatal(err)
			}
		}
		if err := LinkExports(t.Context(), g, 50); err != nil {
			t.Fatal(err)
		}
		b := g.Index.Exports[ir.ExportKey{Path: "b", Name: "load"}]
		if len(b.Values) != 1 || b.Values[0].Ref != impl || b.Values[0].Confidence != ir.Exact || len(b.Items) != 1 || b.Items[0].Ref != ir.ExportItemRef("api", 0) {
			t.Fatalf("linked: %+v", b)
		}
		types := g.Index.Exports[ir.ExportKey{Path: "types", Name: "load"}]
		if len(types.Values) != 0 || len(types.Declarations) != 1 || types.Declarations[0].Ref != impl {
			t.Fatalf("type boundary: %+v", types)
		}
	}
}

// +case=Cancellation and proof limits never publish an incomplete export table.
func TestExportBudget(t *testing.T) {
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	rule := ir.ExportRule{Key: ir.ExportKey{Path: "lib", Name: "f"}, Item: ir.ExportItemRef("lib", 0), Declaration: ir.DeclarationRef("lib", 0), Space: ir.ValueSpace}
	if err := g.AddExport(rule, 1); err != nil {
		t.Fatal(err)
	}
	if err := g.AddExport(rule, 1); !errors.Is(err, ir.ErrEvidenceLimit) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := LinkExports(ctx, g, 10); !errors.Is(err, context.Canceled) || g.Index.Exports != nil {
		t.Fatal(err)
	}
	if err := LinkExports(t.Context(), g, 2); !errors.Is(err, ir.ErrEvidenceLimit) || g.Index.Exports != nil {
		t.Fatal(err)
	}
}

// +case=A later, stronger route revisits an already propagated export
// without paying for a second copy of the fact or moving the candidate.
// +link=component://docs/compiler/README.md#固定点求解
func TestExportStrengtheningAtEvidenceLimit(t *testing.T) {
	first, second := ir.DeclarationRef("lib", 0), ir.DeclarationRef("lib", 1)
	source := ir.ExportKey{Path: "lib", Name: "f"}
	mid := ir.ExportKey{Path: "mid", Name: "f"}
	bridge := ir.ExportKey{Path: "bridge", Name: "f"}
	api := ir.ExportKey{Path: "api", Name: "f"}
	rules := []ir.ExportRule{
		{Key: source, Declaration: first, Space: ir.TypeSpace},
		{Key: source, Declaration: second, Space: ir.TypeSpace},
		{Key: bridge, From: source, Confidence: ir.Speculative},
		{Key: mid, From: source, Confidence: ir.Exact},
		{Key: bridge, From: mid, Confidence: ir.Exact},
		{Key: api, From: bridge, Confidence: ir.Exact},
	}
	const facts = 4 * 2 // Two targets for each of four keys.
	limit := len(rules) + facts
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	for _, r := range rules {
		if err := g.AddExport(r, limit); err != nil {
			t.Fatal(err)
		}
	}
	if err := LinkExports(t.Context(), g, limit-1); !errors.Is(err, ir.ErrEvidenceLimit) || g.Index.Exports != nil || g.ProofCount() != len(rules) {
		t.Fatal(err, g.ProofCount())
	}
	if err := LinkExports(t.Context(), g, limit); err != nil {
		t.Fatal(err)
	}
	want := []ir.BindingTarget{{Ref: first, Confidence: ir.Constrained}, {Ref: second, Confidence: ir.Constrained}}
	if got := g.Index.Exports[api].Types; !slices.Equal(got, want) || g.ProofCount() != limit {
		t.Fatalf("types=%v proofs=%d", got, g.ProofCount())
	}
}

// +case=Boundary evidence follows aliases and cycles without inventing declarations.
func TestExportBoundaries(t *testing.T) {
	key := ir.ExportKey{Path: "a", Name: "read"}
	alias := ir.ExportKey{Path: "b", Name: "load"}
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	for _, r := range []ir.ExportRule{
		{Key: key, Boundary: ir.ExportExternal, Confidence: ir.Exact},
		{Key: alias, Boundary: ir.ExportUnavailable, Confidence: ir.Exact},
		{Key: alias, From: key, Confidence: ir.Exact},
		{Key: key, From: alias, Confidence: ir.Exact},
	} {
		if err := g.AddExport(r, 8); err != nil {
			t.Fatal(err)
		}
	}
	if err := LinkExports(t.Context(), g, 7); !errors.Is(err, ir.ErrEvidenceLimit) || g.Index.Exports != nil {
		t.Fatal(err)
	}
	if err := LinkExports(t.Context(), g, 8); err != nil {
		t.Fatal(err)
	}
	for _, k := range []ir.ExportKey{key, alias} {
		b := g.Index.Exports[k]
		if b.Boundary != ir.ExportExternal|ir.ExportUnavailable || len(b.Declarations) != 0 || len(b.Items) != 0 {
			t.Errorf("%+v: %+v", k, b)
		}
	}
}

// +case=Re-export paths keep their original name and independent value permission.
// +link=component://docs/compiler/analysis.md#模块导出表
func TestExternalExportPaths(t *testing.T) {
	source := ir.ExportKey{Path: "bridge", Name: "open"}
	alias := ir.ExportKey{Path: "api", Name: "load"}
	original := ir.ExternalSymbol{Module: "tools", Name: "create"}
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	for _, rule := range []ir.ExportRule{
		{Key: source, Boundary: ir.ExportExternal, External: original, Confidence: ir.Exact},
		{Key: alias, From: source, TypeOnly: true, Confidence: ir.Exact},
		{Key: source, From: alias, Confidence: ir.Exact},
	} {
		if err := g.AddExport(rule, 6); err != nil {
			t.Fatal(err)
		}
	}
	if err := LinkExports(t.Context(), g, 6); err != nil {
		t.Fatal(err)
	}
	restricted := original
	restricted.TypeOnly = true
	if got := g.Index.Exports[alias]; !slices.Equal(got.External, []ir.ExternalSymbol{restricted}) || len(got.Declarations) != 0 {
		t.Fatal(got)
	}
	if got := g.Index.Exports[source].External; !slices.Equal(got, []ir.ExternalSymbol{original, restricted}) {
		t.Fatal(got)
	}
}
