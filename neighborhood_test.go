package codegraph

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=An impact query keeps the declaration chain when reporting file and directory endpoints, in either search direction.
// +link=component://docs/query.md
func TestNeighborhoodFollowsOriginalPaths(t *testing.T) {
	docs := []Document{
		{Path: "a/a.go", Content: []byte("package a\nimport \"example.org/m/b\"\nimport \"example.org/m/d\"\nfunc A(){ forward() }\nfunc forward(){ b.B() }\nfunc Other(){ d.D() }")},
		{Path: "b/b.go", Content: []byte("package b\nimport \"example.org/m/c\"\nimport \"example.org/m/d\"\nfunc B(){ c.C() }\nfunc Other(){ d.D() }")},
		{Path: "c/c.go", Content: []byte("package c\nfunc C(){}")},
		{Path: "d/d.go", Content: []byte("package d\nfunc D(){}")},
	}
	g, _, err := Build(t.Context(), "impact", docs, Options{ModulePath: "example.org/m"})
	if err != nil {
		t.Fatal(err)
	}
	a := g.Find("a/a.go", Function, "A")[0].ID
	b := g.Find("b/b.go", Function, "B")[0].ID
	c := g.Find("c/c.go", Function, "C")[0].ID
	d := g.Find("d/d.go", Function, "D")[0].ID
	opts := NeighborhoodOptions{Seeds: []string{a, a}, SourceKinds: []RelationKind{Calls}, MaxHops: 3}
	fwd, err := g.SymbolNeighborhood(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	checkNeighborhood(t, fwd, a, c, d, SymbolDependsOn, 3)
	files, err := g.DocumentNeighborhood(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	checkNeighborhood(t, files, DocumentID("a/a.go"), DocumentID("c/c.go"), DocumentID("d/d.go"), DocumentDependsOn, 3)

	opts.Direction = Dependents
	opts.Seeds = []string{c}
	reverse, err := g.DirectoryNeighborhood(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	checkNeighborhood(t, reverse, DirectoryID("a"), DirectoryID("c"), DirectoryID("d"), DirectoryDependsOn, 2, 3)

	// A whole-file seed can start at any dependency source in that file.
	opts.Seeds = []string{DocumentID("c/c.go")}
	opts.MaxHops = 2
	callers, err := g.DocumentNeighborhood(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	checkNeighborhood(t, callers, DocumentID("a/a.go"), DocumentID("c/c.go"), DocumentID("d/d.go"), DocumentDependsOn, 2)

	opts.Seeds = []string{a}
	opts.Direction = Dependencies
	opts.MaxHops = 1
	direct, err := g.SymbolNeighborhood(t.Context(), opts)
	if err != nil || len(direct.Edges) != 1 || direct.Edges[0].Kind != SymbolCalls ||
		slices.ContainsFunc(direct.Nodes, func(n pkg.ProjectedNode[SymbolKind]) bool { return n.ID == b }) {
		t.Fatalf("one-hop query: %+v, %v", direct, err)
	}
	if g.store != nil {
		t.Fatal("typed neighborhood initialized Cypher")
	}
}

func checkNeighborhood[N, R ~string](t *testing.T, view *pkg.Projection[N, R], source, target, unrelated string, kind R, hops ...int) {
	t.Helper()
	if view.Snapshot != "impact" {
		t.Fatalf("snapshot: %q", view.Snapshot)
	}
	for _, node := range view.Nodes {
		if node.ID == unrelated {
			t.Fatalf("unrelated node reached: %s", unrelated)
		}
	}
	for _, edge := range view.Edges {
		if edge.Source != source || edge.Target != target || edge.Kind != kind {
			continue
		}
		if len(edge.Paths) != len(hops) {
			t.Fatalf("proofs: %+v", edge.Paths)
		}
		for i, path := range edge.Paths {
			if len(path) != hops[i] {
				t.Fatalf("proof lengths: %+v", edge.Paths)
			}
			for j, r := range path {
				if r.Kind != Calls || r.ID == "" || len(r.Evidence) == 0 || (j > 0 && path[j-1].Target != r.Source) {
					t.Fatalf("invalid proof: %+v", path)
				}
			}
		}
		return
	}
	t.Fatalf("missing %s → %s: %+v", source, target, view.Edges)
}

func TestNeighborhoodScopeAndBudgets(t *testing.T) {
	g := built(t, Options{MaxResultRows: 1, MaxQueryHops: 2})
	ctx := t.Context()
	opts := NeighborhoodOptions{Seeds: []string{DocumentID("main.go")}, SourceKinds: []RelationKind{Calls}}
	if v, err := g.DocumentNeighborhood(ctx, opts); !errors.Is(err, ErrQueryBudget) || v != nil {
		t.Fatalf("row budget: %v %v", v, err)
	}
	opts.MaxHops = 3
	if v, err := g.DocumentNeighborhood(ctx, opts); !errors.Is(err, ErrQueryBudget) || v != nil {
		t.Fatalf("hop budget: %v %v", v, err)
	}
	for _, opts := range []NeighborhoodOptions{
		{Direction: "sideways"}, {MaxHops: -1}, {SourceKinds: []RelationKind{InDirectory}}, {Seeds: []string{"missing"}},
	} {
		if v, err := g.DirectoryNeighborhood(ctx, opts); err == nil || v != nil {
			t.Fatalf("accepted invalid options: %+v", opts)
		}
	}
	if v, err := g.SymbolNeighborhood(ctx, NeighborhoodOptions{}); err != nil || len(v.Nodes)+len(v.Edges) != 0 {
		t.Fatalf("empty seeds: %v %v", v, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if v, err := g.SymbolNeighborhood(cancelled, NeighborhoodOptions{}); !errors.Is(err, context.Canceled) || v != nil {
		t.Fatalf("cancellation: %v %v", v, err)
	}
}
