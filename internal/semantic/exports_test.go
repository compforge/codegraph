package semantic

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// +case=A diamond with a back edge and multiple strengths converges independently of registration order.
// +link=component://docs/compiler.md
func TestLinkExportRoutes(t *testing.T) {
	api := ExportKey{"api", "load"}
	source := ExportKey{"lib", "fetch"}
	impl := DeclarationRef("lib", 0)
	item := ExportItemRef("lib", 0)
	rules := []ExportRule{
		{Key: source, Item: item, Declaration: impl, Space: ValueSpace},
		{Key: api, From: source, Confidence: Constrained},
		{Key: api, Item: ExportItemRef("api", 0)},
		{Key: ExportKey{"mid", "load"}, From: source, Confidence: Exact},
		{Key: api, From: ExportKey{"mid", "load"}, Confidence: Exact},
		{Key: ExportKey{Path: "a"}, From: ExportKey{Path: "api"}, Confidence: Exact},
		{Key: ExportKey{Path: "b"}, From: ExportKey{Path: "a"}, Confidence: Exact},
		{Key: ExportKey{Path: "a"}, From: ExportKey{Path: "b"}, Confidence: Exact},
		{Key: ExportKey{Path: "types"}, From: ExportKey{Path: "b"}, Confidence: Exact, TypeOnly: true},
	}
	for _, reverse := range []bool{false, true} {
		g := NewGraph(BuildScope{}, Limits{})
		if reverse {
			slices.Reverse(rules)
		}
		for _, rule := range rules {
			if err := g.AddExport(rule, 50); err != nil {
				t.Fatal(err)
			}
		}
		if err := g.LinkExports(t.Context(), 50); err != nil {
			t.Fatal(err)
		}
		b := g.Index.Exports[ExportKey{"b", "load"}]
		if len(b.Values) != 1 || b.Values[0].Ref != impl || b.Values[0].Confidence != Exact || len(b.Items) != 1 || b.Items[0].Ref != ExportItemRef("api", 0) {
			t.Fatalf("linked: %+v", b)
		}
		types := g.Index.Exports[ExportKey{"types", "load"}]
		if len(types.Values) != 0 || len(types.Declarations) != 1 || types.Declarations[0].Ref != impl {
			t.Fatalf("type boundary: %+v", types)
		}
	}
}

// +case=Cancellation and proof limits never publish an incomplete export table.
func TestExportBudget(t *testing.T) {
	g := NewGraph(BuildScope{}, Limits{})
	rule := ExportRule{Key: ExportKey{"lib", "f"}, Item: ExportItemRef("lib", 0), Declaration: DeclarationRef("lib", 0), Space: ValueSpace}
	if err := g.AddExport(rule, 1); err != nil {
		t.Fatal(err)
	}
	if err := g.AddExport(rule, 1); !errors.Is(err, ErrEvidenceLimit) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := g.LinkExports(ctx, 10); !errors.Is(err, context.Canceled) || g.Index.Exports != nil {
		t.Fatal(err)
	}
	if err := g.LinkExports(t.Context(), 2); !errors.Is(err, ErrEvidenceLimit) || g.Index.Exports != nil {
		t.Fatal(err)
	}
}
