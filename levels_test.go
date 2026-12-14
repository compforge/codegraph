package codegraph

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// +case=Both submission routes publish the three levels before any query, even if a result budget is smaller than the graph.
// +link=component://docs/build.md
func TestBuildPublishesGraphLevels(t *testing.T) {
	opts := Options{ModulePath: "example.org/demo", MaxResultRows: 1}
	docs := documents(fixture(), "main.go", "lib/work.go", "helper.go")
	batch, _, err := Build(t.Context(), "levels", docs, opts)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewBuilder("levels", opts)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExtractor(t, nil)
	for _, doc := range docs {
		if err := b.Add(extractTestFacts(t, e, doc.Path, string(doc.Content))); err != nil {
			t.Fatal(err)
		}
	}
	explicit, _, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []*Graph{batch, explicit} {
		entry := g.Find("main.go", Function, "Entry")[0].ID
		work := g.Find("lib/work.go", Function, "Work")[0].ID
		symbols := g.levels.symbols.outgoing[entry][directEdge[SymbolRelationKind]{work, SymbolCalls}]
		files := g.levels.documents.outgoing[DocumentID("main.go")][directEdge[DocumentRelationKind]{DocumentID("lib/work.go"), DocumentDependsOn}]
		dirs := g.levels.directories.outgoing[DirectoryID(".")][directEdge[DirectoryRelationKind]{DirectoryID("lib"), DirectoryDependsOn}]
		if len(symbols) != 2 || !reflect.DeepEqual(symbols, files) || !reflect.DeepEqual(files, dirs) {
			t.Fatalf("parallel proofs not shared: %v %v %v", symbols, files, dirs)
		}
		for _, id := range dirs {
			r := g.relations[id]
			if r.Kind != Calls || r.Source != entry || r.Target != work {
				t.Fatal("missing publication evidence", id)
			}
		}
		if g.store != nil {
			t.Fatal("building direct edges initialized Cypher")
		}
		if v, err := g.DocumentGraph(t.Context(), ProjectionOptions{}); !errors.Is(err, ErrQueryBudget) || v != nil {
			t.Fatalf("query limit: %v %v", v, err)
		}
		if g.store != nil {
			t.Fatal("typed query initialized Cypher")
		}
	}
}

// +case=Additional documents rebind every level in the next publication without changing an earlier snapshot.
func TestLevelsAcrossPublications(t *testing.T) {
	b, err := NewBuilder("versions", Options{ModulePath: "example.org/demo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.addDocumentsSync(t.Context(), documents(fixture(), "main.go", "helper.go")...); err != nil {
		t.Fatal(err)
	}
	before := b.Result()
	opts := ProjectionOptions{SourceKinds: []RelationKind{Calls}}
	old := projectForTest(t, before, before.DocumentGraph, opts)
	if _, err = b.addDocumentsSync(t.Context(), documents(fixture(), "lib/work.go")...); err != nil {
		t.Fatal(err)
	}
	after := b.Result()
	if len(after.levels.symbols.nodes) <= len(before.levels.symbols.nodes) ||
		len(projectForTest(t, after, after.DocumentGraph, opts).Edges) != len(old.Edges)+1 ||
		len(projectForTest(t, after, after.DirectoryGraph, opts).Edges) != 1 {
		t.Fatal("incomplete second publication")
	}
	if !reflect.DeepEqual(old, projectForTest(t, before, before.DocumentGraph, opts)) || len(projectForTest(t, before, before.DirectoryGraph, opts).Edges) != 0 {
		t.Fatal("earlier publication was changed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if g, err := newGraph(ctx, after.snapshot, b.opts, after.nodes, after.relations, after.report); !errors.Is(err, context.Canceled) || g != nil {
		t.Fatalf("canceled assembly: %v %v", g, err)
	}
	if _, err := b.addDocumentsSync(t.Context(), Document{Path: "main.go", Content: []byte("package other")}); !errors.Is(err, ErrSnapshotChanged) || b.Result() != after {
		t.Fatalf("conflict replaced prior publication: %v", err)
	}
}

// +case=Within-file calls remain available as intermediate hops, but projected file adjacency never joins distinct declarations.
func TestIndexedDirectAndIndirectEvidence(t *testing.T) {
	docs := []Document{
		{Path: "main.go", Content: []byte("package app\nimport \"example.org/m/b\"\nimport \"example.org/m/c\"\nfunc Start(){b.B();c.C()}")},
		{Path: "b/b.go", Content: []byte("package b\nimport \"example.org/m/c\"\nfunc B(){next()}\nfunc next(){c.C()}")},
		{Path: "c/c.go", Content: []byte("package c\nfunc C(){}")},
	}
	g, _, err := Build(t.Context(), "paths", docs, Options{ModulePath: "example.org/m"})
	if err != nil {
		t.Fatal(err)
	}
	opts := ProjectionOptions{Endpoints: []string{DirectoryID("."), DirectoryID("c")}, SourceKinds: []RelationKind{Calls}, MaxHops: 3}
	v := projectForTest(t, g, g.DirectoryGraph, opts)
	if len(v.Edges) != 1 || len(v.Edges[0].Paths) != 2 || len(v.Edges[0].Paths[0]) != 1 || len(v.Edges[0].Paths[1]) != 3 {
		t.Fatalf("unexpected proofs: %+v", v)
	}
	opts.MaxHops = 1
	if v := projectForTest(t, g, g.DirectoryGraph, opts); len(v.Edges) != 1 || len(v.Edges[0].Paths) != 1 {
		t.Fatalf("query mutated direct edges: %+v", v)
	}
}
