package semantics_test

import (
	"context"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

func query(t *testing.T, g *codegraph.Graph, q string, params map[string]any) []map[string]any {
	t.Helper()
	rows, err := g.Query(context.Background(), q, params)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func checkDependencyEvidence(t *testing.T, g *codegraph.Graph, proof string) {
	t.Helper()
	// +case=Each resolution contributes exactly one proof at each published dependency level.
	for _, level := range []struct {
		name  string
		edges []codegraph.Relation
	}{{"Document", g.DocumentDependencies()}, {"Directory", g.DirectoryDependencies()}} {
		found := 0
		for _, edge := range level.edges {
			if slices.Contains(edge.SourceRelationIDs, proof) {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("%s projections of %s: %d", level.name, proof, found)
		}
	}
}

// addDocumentsSync keeps existing build-contract tests focused on the final
// published batch while production callers use AddDocuments followed by Wait.
func addDocumentsSync(g *codegraph.Batch, ctx context.Context, docs ...codegraph.Document) (analysis.GraphReport, error) {
	if err := g.AddDocuments(ctx, docs...); err != nil {
		return g.Report(), err
	}
	return g.Wait(ctx)
}

func documents(source fstest.MapFS, paths ...string) []codegraph.Document {
	out := make([]codegraph.Document, 0, len(paths))
	for _, path := range paths {
		out = append(out, codegraph.Document{Path: path, Content: source[path].Data})
	}
	return out
}

func buildTestBuilder(ctx context.Context, snapshot string, docs []codegraph.Document, opts codegraph.Options) (*codegraph.Batch, analysis.GraphReport, error) {
	b, err := codegraph.NewBatch(snapshot, opts)
	if err != nil {
		return nil, analysis.GraphReport{}, err
	}
	if err := b.AddDocuments(ctx, docs...); err != nil {
		return b, b.Report(), err
	}
	report, err := b.Wait(ctx)
	return b, report, err
}

// Size the first publication exactly so an extra document exercises rollback
// even when the graph vocabulary changes.
func builderAtRelationLimit(t *testing.T, doc codegraph.Document) *codegraph.Batch {
	t.Helper()
	docs := []codegraph.Document{doc}
	_, first, err := codegraph.Analyze(t.Context(), "budget", docs, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := buildTestBuilder(t.Context(), "budget", docs, codegraph.Options{
		Resources: codegraph.ResourcePolicy{MaxRelations: first.Relations},
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}
