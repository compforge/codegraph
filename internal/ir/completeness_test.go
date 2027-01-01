package ir

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// +case=An unchecked import and a confirmed static miss both stop at the
// structural level. Only the latter is actionable for document discovery.
// +link=component://docs/ir/README.md#导入完整性
func TestImportCompleteness(t *testing.T) {
	ctx := graph.GapContext{Through: graph.O2}
	row := &ModuleResolution{}
	n := Node{NodeKind: pkg.Import, Binding: &ModuleBinding{module: row}, Location: &SourceLocation{}}
	source := Node{NodeKind: pkg.Import, Binding: &ModuleBinding{}, Location: &SourceLocation{}}
	if got := slices.Collect(source.Gaps(ctx)); !slices.Equal(got, []graph.Gap{{Kind: UncheckedModule, Required: graph.O1}}) {
		t.Fatalf("unbound source site: %v", got)
	}
	for _, tc := range []struct {
		status ModuleStatus
		want   graph.Level
		gap    graph.GapKind
	}{
		{ModuleUnknown, graph.O0, UncheckedModule},
		{ModuleMissing, graph.O0, MissingModule},
		{ModuleDeferred, graph.O0, DeferredModule},
		{ModuleResolved, graph.O2, ""},
		{ModuleExternal, graph.O2, ""},
		{ModuleDynamic, graph.O2, ""},
		{ModuleMissing, graph.O0, MissingModule},
	} {
		row.Status = tc.status
		n.Level = graph.EvaluateLevel(n, ctx)
		var want []graph.Gap
		if tc.gap != "" {
			want = []graph.Gap{{Kind: tc.gap, Required: graph.O1}}
		}
		if got := slices.Collect(n.Gaps(ctx)); n.Level != tc.want || !slices.Equal(got, want) {
			t.Fatalf("status %d: level %q, gaps %v", tc.status, n.Level, got)
		}
	}
	if graph.EvaluateLevel(Node{NodeKind: pkg.Function}, ctx) != graph.Unknown {
		t.Fatal("unimplemented rule claimed completeness")
	}
}

func TestImportEdgeCompleteness(t *testing.T) {
	ctx := graph.GapContext{Through: graph.O1}
	e := Edge{RelationKind: pkg.Imports}
	if got := slices.Collect(e.Gaps(ctx)); len(got) != 2 || got[0].Kind != MissingTarget || got[1].Kind != MissingEvidence {
		t.Fatal(got)
	}
	e.Edge = DocumentRef("a.ts").To(DocumentRef("b.ts"))
	if graph.EvaluateLevel(e, ctx) != graph.O0 {
		t.Fatal("missing evidence")
	}
	e.Evidence, e.Confidence = []Evidence{{Confidence: Exact, Basis: "module"}}, Exact
	if graph.EvaluateLevel(e, ctx) != graph.O1 {
		t.Fatal(e)
	}
}
