package graph

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg"
)

// Exercise query policy on graph values alone, including DAGs and cyclic input.
func namespaceQueryGraph() *Graph {
	g := &Graph{facts: Facts{nodes: map[string]pkg.Node{}, relations: emission.EdgeTable{}}, timeout: time.Second, limits: graphstore.Limits{Hops: 8, Rows: 100, Bytes: 1 << 20}}
	for _, n := range []pkg.Node{
		{ID: "root", Kind: pkg.Module}, {ID: "a", Kind: pkg.Namespace}, {ID: "b", Kind: pkg.Namespace},
		{ID: "class", Kind: pkg.Class, Location: &pkg.Location{Path: "a.ts"}, Markers: []pkg.Marker{{Text: "original"}}},
		{ID: "f", Kind: pkg.Method}, {ID: "g", Kind: pkg.Function},
	} {
		g.nodes[n.ID] = n
	}
	for _, r := range []pkg.Relation{
		{ID: "ra", Source: "root", Target: "a", Kind: pkg.Contains, Confidence: pkg.Exact},
		{ID: "rb", Source: "root", Target: "b", Kind: pkg.Contains, Confidence: pkg.Constrained},
		{ID: "ac", Source: "a", Target: "class", Kind: pkg.Contains, Confidence: pkg.Exact},
		{ID: "bc", Source: "b", Target: "class", Kind: pkg.Contains, Confidence: pkg.Constrained},
		{ID: "cf", Source: "class", Target: "f", Kind: pkg.Contains, Confidence: pkg.Exact},
		{ID: "ag", Source: "a", Target: "g", Kind: pkg.Contains, Confidence: pkg.Exact},
	} {
		g.relations[r.ID] = fixtureEdge(r)
	}
	return g
}

func TestNamespaceQueriesConfidenceIdentityAndDetachment(t *testing.T) {
	g := namespaceQueryGraph()
	ctx := context.Background()
	got, err := g.NamespaceAncestors(ctx, "f", NamespaceOptions{})
	if err != nil || len(got) != 3 || got[0].Node.ID != "class" || got[2].Depth != 3 {
		t.Fatal(got, err)
	}
	got[0].Node.Location.Path = "bad"
	got[0].Node.Markers[0].Text = "bad"
	if g.nodes["class"].Location.Path != "a.ts" || g.nodes["class"].Markers[0].Text != "original" {
		t.Fatal("query aliases graph")
	}
	got, err = g.NamespaceAncestors(ctx, "f", NamespaceOptions{MinConfidence: pkg.Constrained})
	if err != nil || len(got) != 4 || got[1].Node.ID != "a" || got[2].Node.ID != "b" {
		t.Fatal(got, err)
	}
	got, err = g.CommonNamespaces(ctx, []string{"f", "g", "f"}, NamespaceOptions{})
	if err != nil || len(got) != 2 || got[0].Node.ID != "a" || got[0].Depth != 2 {
		t.Fatal(got, err)
	}
	self, err := g.NamespaceAncestors(ctx, "class", NamespaceOptions{})
	if err != nil || len(self) != 3 || self[0].Depth != 0 {
		t.Fatal(self, err)
	}
	for _, ids := range [][]string{nil, {"missing"}, {"f", "missing"}} {
		got, err := g.CommonNamespaces(ctx, ids, NamespaceOptions{})
		if err != nil || len(got) != 0 {
			t.Fatal(got, err)
		}
	}
	for _, opts := range []NamespaceOptions{{MinConfidence: "bogus"}} {
		if _, err := g.NamespaceAncestors(ctx, "f", opts); err == nil {
			t.Fatal("invalid options accepted")
		}
	}
}

func TestNamespaceQueriesBudgetsCancellationAndCycles(t *testing.T) {
	for _, kind := range []string{"hops", "rows", "bytes", "cancel"} {
		t.Run(kind, func(t *testing.T) {
			g := namespaceQueryGraph()
			ctx := context.Background()
			want := graphstore.ErrBudget
			switch kind {
			case "hops":
				g.limits.Hops = 2
			case "rows":
				g.limits.Rows = 2
			case "bytes":
				g.limits.Bytes = 1
			case "cancel":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = context.Canceled
			}
			got, err := g.NamespaceAncestors(ctx, "f", NamespaceOptions{})
			if !errors.Is(err, want) || got != nil {
				t.Fatal(got, err)
			}
		})
	}
	g := namespaceQueryGraph()
	g.limits.Hops = 3
	before, err := g.NamespaceAncestors(context.Background(), "f", NamespaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	g = namespaceQueryGraph()
	g.limits.Hops = 3
	g.relations["cycle"] = fixtureEdge(pkg.Relation{ID: "cycle", Source: "class", Target: "root", Kind: pkg.Contains, Confidence: pkg.Exact})
	after, err := g.NamespaceAncestors(context.Background(), "f", NamespaceOptions{})
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal(after, err)
	}
}

func TestDocumentNamespaceIsExplicit(t *testing.T) {
	g := namespaceQueryGraph()
	g.nodes["doc"] = pkg.Node{ID: "doc", Kind: pkg.DocumentNodeKind}
	// The declared class has a source location, yet the language can select it
	// as its document root. An unrelated synthetic contribution is not a root.
	g.relations["org"] = fixtureEdge(pkg.Relation{ID: "org", Source: "doc", Target: "class", Kind: pkg.InNamespace, Confidence: pkg.Exact, Evidence: []pkg.Evidence{{Basis: "document_namespace", Confidence: pkg.Exact, Location: &pkg.Location{Path: "a.ts"}}}})
	g.relations["unrelated"] = fixtureEdge(pkg.Relation{ID: "unrelated", Source: "doc", Target: "b", Kind: pkg.Declares, Confidence: pkg.Exact})
	got, err := g.NamespaceAncestors(context.Background(), "doc", NamespaceOptions{})
	if err != nil || len(got) != 3 || got[0].Node.ID != "class" || got[0].Depth != 1 {
		t.Fatal(got, err)
	}
	for _, match := range got {
		if len(match.Paths) != 1 || len(match.Paths[0].Relations) != match.Depth || match.Paths[0].Nodes[0].ID != "doc" || match.Paths[0].Nodes[match.Depth].ID != match.Node.ID {
			t.Fatal(match)
		}
	}
	got[0].Paths[0].Relations[0].Evidence[0].Location.Path = "mutated"
	if g.relations["org"].Evidence[0].Location.Path != "a.ts" {
		t.Fatal("proof aliases graph")
	}
}

func TestNamespaceProofConfidenceAndCache(t *testing.T) {
	g := namespaceQueryGraph()
	// A weaker direct route is shorter than the exact route via a. The result
	// must explain the selected route, not borrow confidence from a longer one.
	g.relations["shortcut"] = fixtureEdge(pkg.Relation{ID: "shortcut", Source: "root", Target: "class", Kind: pkg.Contains, Confidence: pkg.Constrained})
	ctx := context.Background()
	for _, tc := range []struct {
		minimum    pkg.Confidence
		depth      int
		confidence pkg.Confidence
	}{{pkg.Exact, 3, pkg.Exact}, {pkg.Constrained, 2, pkg.Constrained}} {
		matches, err := g.CommonNamespaces(ctx, []string{"f", "g"}, NamespaceOptions{MinConfidence: tc.minimum, Kinds: []pkg.NodeKind{pkg.Module}})
		if err != nil || len(matches) != 1 || matches[0].Depth != tc.depth || matches[0].Confidence != tc.confidence || len(matches[0].Paths) != 2 {
			t.Fatal(matches, err)
		}
		for i, path := range matches[0].Paths {
			if path.Nodes[0].ID != []string{"f", "g"}[i] {
				t.Fatal("lost input provenance", path)
			}
		}
	}
	index := g.namespaceIndex
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := g.NamespaceAncestors(ctx, "f", NamespaceOptions{}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if g.namespaceIndex != index {
		t.Fatal("index rebuilt")
	}
}

func TestNamespaceEqualDistanceUsesStrongerProof(t *testing.T) {
	g := namespaceQueryGraph()
	// Both paths from class to root have two hops. Only the path through a is exact.
	matches, err := g.NamespaceAncestors(context.Background(), "class", NamespaceOptions{MinConfidence: pkg.Constrained, Kinds: []pkg.NodeKind{pkg.Module}})
	if err != nil || len(matches) != 1 || matches[0].Confidence != pkg.Exact || matches[0].Paths[0].Nodes[1].ID != "a" {
		t.Fatal(matches, err)
	}
}

func TestNamespaceRoleComesFromMembership(t *testing.T) {
	g := namespaceQueryGraph()
	g.nodes["outer"] = pkg.Node{ID: "outer", Kind: pkg.Function}
	g.relations["local"] = fixtureEdge(pkg.Relation{ID: "local", Source: "outer", Target: "f", Kind: pkg.Contains, Confidence: pkg.Exact})
	matches, err := g.NamespaceAncestors(context.Background(), "f", NamespaceOptions{Kinds: []pkg.NodeKind{pkg.Function}})
	if err != nil || len(matches) != 1 || matches[0].Node.ID != "outer" {
		t.Fatal(matches, err)
	}
}
