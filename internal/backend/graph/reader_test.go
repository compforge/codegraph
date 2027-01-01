package graph

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
	"github.com/qiankunli/GoGraph/cypher/expr"
)

// +case=Scalar and whole properties agree and parallel edges retain their source identities across paths.
// +link=component://docs/backend/query.md
func TestReaderProjection(t *testing.T) {
	loc := pkg.Location{Path: "a.go", Line: 1}
	nodes := map[string]pkg.Node{"a": {ID: "a", Kind: pkg.Function, Name: "A", Location: &loc}, "b": {ID: "b", Kind: pkg.Function, Name: "B", Location: &loc}}
	edges := map[string]pkg.Relation{}
	for _, id := range []string{"call1", "call2", "loop"} {
		src := "a"
		if id == "loop" {
			src = "b"
		}
		edges[id] = pkg.Relation{ID: id, Kind: pkg.Calls, Source: src, Target: "b", Confidence: pkg.Exact, Location: loc, Evidence: []pkg.Evidence{{Basis: id, Confidence: pkg.Exact}}}
	}
	g := newGraphFixture(nodes, edges, analysis.GraphReport{Snapshot: "test"}, graphstore.Limits{Rows: 100, Bytes: 1 << 20, Hops: 3}, time.Second)
	idx, err := g.queryIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	check := func(id uint64, all expr.MapValue, lookup func(uint64, string) (expr.Value, bool)) {
		t.Helper()
		for key, want := range all {
			if got, ok := lookup(id, key); !ok || !reflect.DeepEqual(got, want) {
				t.Fatalf("%s = %v, want %v", key, got, want)
			}
		}
		if v, ok := lookup(id, "missing"); ok || v != nil {
			t.Fatalf("missing = %v, %v", v, ok)
		}
	}
	for id := range idx.Nodes() {
		check(id, idx.NodeProperties(id), idx.NodeProperty)
		for edge := range idx.Outgoing(id) {
			check(edge.ID, idx.RelationshipProperties(edge.ID), idx.RelationshipProperty)
		}
	}
	rows, err := g.Query(t.Context(), "MATCH p=(a {id:'a'})-[:calls*2..2]->(b) RETURN p", nil)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		path := row["p"].(pkg.Path)
		first := path.Relations[0]
		if !reflect.DeepEqual(first, edges[first.ID]) || seen[first.ID] || path.Relations[1].ID != "loop" {
			t.Fatal(path)
		}
		seen[first.ID] = true
	}
}

// +case=Unsupported Cypher returns an explicit error with no partial rows.
func TestReaderUnsupportedQuery(t *testing.T) {
	g := newGraphFixture(nil, nil, analysis.GraphReport{}, graphstore.Limits{Hops: 3}, time.Second)
	rows, err := g.Query(t.Context(), "MATCH (a) WHERE EXISTS { MATCH (a)-->(b) } RETURN a", nil)
	if rows != nil || !errors.Is(err, graphstore.ErrUnsupportedQuery) {
		t.Fatal(rows, err)
	}
}

// +case=A single aggregated result cannot bypass the collection budget.
func TestReaderCollectBudget(t *testing.T) {
	nodes := map[string]pkg.Node{"a": {ID: "a", Kind: pkg.Function}, "b": {ID: "b", Kind: pkg.Function}}
	g := newGraphFixture(nodes, nil, analysis.GraphReport{}, graphstore.Limits{Rows: 1, Bytes: 1 << 20, Hops: 3}, time.Second)
	rows, err := g.Query(t.Context(), "MATCH (n) RETURN collect(n.id) AS ids", nil)
	if rows != nil || !errors.Is(err, graphstore.ErrBudget) {
		t.Fatal(rows, err)
	}
}
