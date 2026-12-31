package ir

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Publishing a completed result needs no solver or derived index.
// +link=component://docs/ir/README.md#事实的生命周期
func TestResultWithoutWorkingState(t *testing.T) {
	ctx := t.Context()
	g := mergedGraph(t)
	g.RecordFindings(Finding{Path: "types.ts", Code: "unresolved_reference"})
	before, err := g.View(ctx)
	if err != nil {
		t.Fatal(err)
	}

	g.Analysis = Analysis{}
	g.Index = Index{}
	if err := g.Result.Verify(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := g.Result.View(ctx)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("publication changed after discarding working state: %v", err)
	}
	if !reflect.DeepEqual(g.Index, Index{}) || !reflect.DeepEqual(g.Analysis, Analysis{}) {
		t.Fatal("publication recreated compiler state")
	}
}

// +case=Live admission, declaration reuse and reconstruction all agree on
// namespace roots, members, constructors, edge identities and gitlinks.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestIndexReconstruction(t *testing.T) {
	ctx := t.Context()
	const path = "model.ts"
	root := SyntheticRef("module")
	owner, ctor := DeclarationRef(path, 0), DeclarationRef(path, 1)
	source := NewSources(AnalysisScope{})
	source.AddDocument(Facts{Path: "vendor", Gitlink: "commit"})
	source.AddDocument(Facts{
		Path: path, Namespace: &NamespaceDeclaration{Root: root, Kind: pkg.Module, Name: "model", Basis: "module"},
		Declarations: []Declaration{
			{Name: "Box", Kind: "class", Parent: -1, Span: Span{End: 30}},
			{Name: "constructor", Kind: "constructor", Parent: 0, Span: Span{Start: 5, End: 15}},
		},
	})
	g := source.ForkSources()
	if err := g.DeclareSources(ctx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(source.Index, g.Index) {
		t.Fatal("declaration reuse changed lookups")
	}

	key := g.Edges[0].Key()
	g.AddEvidence(key, Evidence{Confidence: Exact, Basis: "independent"})
	if _, err := g.MemberDocuments(ctx); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := g.Result.buildIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rebuilt.memberDocuments != nil {
		t.Fatal("rebuilt a lazy lookup eagerly")
	}
	restored := Graph{Result: g.Result, Index: rebuilt}
	if restored.Roots[path] != root || restored.Gitlinks["vendor"] != DocumentRef("vendor") ||
		!slices.Equal(restored.Namespace(root).Members("Box"), []Ref{owner}) ||
		!slices.Equal(restored.Constructors(owner), []Ref{ctor}) ||
		restored.EvidenceCount != len(restored.Edges)+1 {
		t.Fatal("incomplete restored index")
	}
	for id, e := range g.Edges {
		if got, ok := restored.EdgeID(e.Key()); !ok || got != id {
			t.Fatalf("edge %d restored as %d, found=%v", id, got, ok)
		}
	}
	if _, err := restored.MemberDocuments(ctx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g.Index, restored.Index) {
		t.Fatal("rebuilt lookups differ from live lookups")
	}
	if source.EvidenceCount != len(source.Edges) {
		t.Fatal("solve changed source evidence")
	}
}

func TestIndexReconstructionFailure(t *testing.T) {
	g := mergedGraph(t)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := g.Result.buildIndex(canceled); !errors.Is(err, context.Canceled) || !reflect.DeepEqual(got, Index{}) {
		t.Fatalf("canceled reconstruction: %v, %v", got, err)
	}
	g.Edges = append(g.Edges, g.Edges[0])
	if got, err := g.Result.buildIndex(t.Context()); err == nil || !reflect.DeepEqual(got, Index{}) {
		t.Fatal("duplicate relation accepted or partial index returned")
	}
}
