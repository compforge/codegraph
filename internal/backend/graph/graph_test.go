package graph

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

func TestEvidenceDetachedAcrossAccessAndQuery(t *testing.T) {
	ctx := context.Background()
	loc := pkg.Location{Path: "a.go", Line: 1, Column: 1}
	nodes := map[string]pkg.Node{"a": {ID: "a", Kind: pkg.Function, Name: "entry", Location: &loc}, "b": {ID: "b", Kind: pkg.Function, Name: "target", Location: &loc}}
	relations := map[string]pkg.Relation{"r": {ID: "r", Source: "a", Target: "b", Kind: pkg.Calls, Confidence: pkg.Exact, Evidence: []pkg.Evidence{{Basis: "call", Confidence: pkg.Exact}}, Location: loc}}
	g := newGraphFixture(nodes, relations, analysis.GraphReport{Snapshot: "proofs"}, graphstore.Limits{Rows: 100, Bytes: 1 << 20, Hops: 8}, time.Second)
	var original pkg.Relation
	for _, r := range g.Relations() {
		if r.Kind == pkg.Calls {
			original = r
			break
		}
	}
	// Supporting evidence is optional; inject one to exercise pointer ownership.
	proofLocation := original.Location
	original.Evidence[0].Location = &proofLocation
	g.relations[original.ID] = fixtureEdge(original)
	mutate := func(r pkg.Relation) { r.Evidence[0].Basis = "mutated"; r.Evidence[0].Location.Path = "mutated" }
	for _, get := range []func() []pkg.Relation{g.Relations, func() []pkg.Relation { return g.RelationsFrom(original.Source) }, func() []pkg.Relation { return g.RelationsTo(original.Target) }} {
		for _, r := range get() {
			if r.ID == original.ID {
				mutate(r)
			}
		}
	}
	rows, err := g.Query(ctx, "MATCH ()-[r:calls]->() RETURN r", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		r := row["r"].(pkg.Relation)
		if r.ID == original.ID {
			mutate(r)
		}
	}
	rows, err = g.Query(ctx, "MATCH p=()-[:calls*1..1]->() RETURN p", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		for _, r := range row["p"].(pkg.Path).Relations {
			if r.ID == original.ID {
				mutate(r)
			}
		}
	}
	if !reflect.DeepEqual(g.relations[original.ID].Relation(original.ID), original) {
		t.Fatal("evidence alias escaped")
	}
	rows, err = g.Query(ctx, "MATCH ()-[r:calls]->() RETURN r.evidenceData AS evidence", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		var proof []pkg.Evidence
		if err := json.Unmarshal([]byte(row["evidence"].(string)), &proof); err != nil || len(proof) == 0 {
			t.Fatal(row, err)
		}
	}
}

// Typed navigation never needs the query index. A canceled first query must
// leave index construction retryable for later, concurrent readers.
func TestSnapshotLazyQueryIndex(t *testing.T) {
	g := newGraphFixture(map[string]pkg.Node{"a": {ID: "a", Kind: pkg.Function, Name: "A", QualifiedName: "A", Location: &pkg.Location{Path: "a.go"}}}, nil, analysis.GraphReport{Snapshot: "lazy"}, graphstore.Limits{Rows: 10, Bytes: 1 << 20, Hops: 8}, time.Second)
	g.SymbolIDs()
	g.DocumentDependencies()
	g.DirectoryDependencies()
	if len(g.Nodes()) != 1 || len(g.Find("a.go", pkg.Function, "A")) != 1 || g.cypherIndex != nil {
		t.Fatal("typed navigation built the query index")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.Query(ctx, "MATCH (n) RETURN n", nil); !errors.Is(err, context.Canceled) || g.cypherIndex != nil {
		t.Fatal("canceled query published an index", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			rows, err := g.Query(context.Background(), "MATCH (n:Function) RETURN n", nil)
			if err != nil || len(rows) != 1 {
				t.Errorf("concurrent first query: %v %v", rows, err)
			}
		})
	}
	wg.Wait()
	if g.cypherIndex == nil {
		t.Fatal("successful query did not retain its index")
	}
}

func fixtureEdge(r pkg.Relation) *emission.Edge {
	r = cloneRelation(r)
	return &emission.Edge{Source: r.Source, Target: r.Target, Kind: r.Kind, Confidence: r.Confidence, Evidence: r.Evidence, Location: &r.Location}
}

func newGraphFixture(nodes map[string]pkg.Node, relations map[string]pkg.Relation, report analysis.GraphReport, limits graphstore.Limits, timeout time.Duration) *Graph {
	edges := emission.EdgeTable{}
	for id, r := range relations {
		edges[id] = fixtureEdge(r)
	}
	g, err := New(context.Background(), emission.Output{Nodes: nodes, Relations: edges}, report, QueryOptions{Limits: limits, Timeout: timeout}, time.Time{})
	if err != nil {
		panic(err)
	}
	return g
}

// +case=A canceled publication never returns a partially indexed graph.
// +link=component://docs/backend/graph.md
func TestCanceledPublication(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	out := emission.Output{Nodes: map[string]pkg.Node{"a": {ID: "a", Kind: pkg.DocumentNodeKind}}}
	if g, err := New(ctx, out, analysis.GraphReport{}, QueryOptions{}, time.Time{}); !errors.Is(err, context.Canceled) || g != nil {
		t.Fatalf("canceled assembly: %v %v", g, err)
	}
}

// +case=Native projections use the emitted edge table directly. Physical
// containment contributes to public counts without allocating stored edges.
// +link=component://docs/resource.md#关系存储
func TestPublicationStorage(t *testing.T) {
	file := "main.go"
	doc := identity.DocumentKey(file).ID()
	loc := &pkg.Location{Path: file}
	out := emission.Output{
		Nodes: map[string]pkg.Node{
			doc: {ID: doc, Kind: pkg.DocumentNodeKind, Path: file},
			"a": {ID: "a", Kind: pkg.Function, Location: loc},
			"b": {ID: "b", Kind: pkg.Function, Location: loc},
		},
		Parents:   map[string]string{"a": doc, "b": doc},
		Relations: emission.EdgeTable{"call": {Source: "a", Target: "b", Kind: pkg.Calls}},
	}
	report := analysis.GraphReport{Snapshot: "test", Nodes: len(out.Nodes), Relations: out.RelationCount()}
	opts := QueryOptions{Limits: graphstore.Limits{Rows: 1, Bytes: 512, Hops: 2}, Timeout: time.Second}
	g, err := New(t.Context(), out, report, opts, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if g.limits != opts.Limits || g.timeout != opts.Timeout {
		t.Fatal("lost query limits")
	}
	if g.relations["call"] != out.Relations["call"] || len(g.relations) != 1 || len(g.Relations()) != 3 {
		t.Fatal("expected one stored edge and two derived placements")
	}
	for _, v := range []View{g.View(), g.Symbols(), g.Documents(), g.Directories()} {
		for range v.Nodes() {
			break
		}
		for range v.Relations() {
			break
		}
	}
	if g.levels.relationLevel(g.relations["call"].Relation("call")) != "symbol" || len(g.SymbolIDs()) != 2 || len(g.DocumentDependencies()) != 0 || len(g.DirectoryDependencies()) != 0 || g.cypherIndex != nil {
		t.Fatal("native views must classify calls without building a Cypher index")
	}
}
