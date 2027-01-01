package graph

import (
	"fmt"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// Benchmark the first query on an already published graph, excluding analysis.
func BenchmarkFirstCypherQuery(b *testing.B) {
	const size = 1000
	nodes := make(map[string]pkg.Node, size)
	edges := make(map[string]pkg.Relation, size)
	for i := range size {
		id := fmt.Sprint(i)
		loc := pkg.Location{Path: "file.go", Line: i + 1}
		nodes[id] = pkg.Node{ID: id, Kind: pkg.Function, Name: id, Location: &loc}
		if i > 0 {
			edges["call"+id] = pkg.Relation{ID: "call" + id, Source: fmt.Sprint(i - 1), Target: id, Kind: pkg.Calls, Location: loc, Confidence: pkg.Exact, Evidence: []pkg.Evidence{{Basis: "call", Confidence: pkg.Exact}}}
		}
	}
	g := newGraphFixture(nodes, edges, analysis.GraphReport{}, graphstore.Limits{Rows: 100, Bytes: 1 << 20, Hops: 8}, time.Minute)
	b.ReportAllocs()
	for b.Loop() {
		g.cypherIndex = nil
		rows, err := g.Query(b.Context(), "MATCH (a:Function {name:'0'})-[:calls]->(b) RETURN b.name AS name", nil)
		if err != nil || len(rows) != 1 || rows[0]["name"] != "1" {
			b.Fatal(rows, err)
		}
	}
}
