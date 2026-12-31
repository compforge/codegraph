package ir

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Adding another proof leaves the same edge in both directions.
// Parallel sites and a recursive call survive growth, release and reconstruction.
// +link=component://docs/resource.md#图视图与邻接索引
func TestTopology(t *testing.T) {
	ctx := t.Context()
	g := NewGraph(AnalysisScope{}, Limits{})
	a, b, c := DeclarationRef("calls", 0), DeclarationRef("calls", 1), DeclarationRef("calls", 2)
	for _, ref := range []Ref{a, b, c} {
		g.RegisterNode(Node{Node: ref.Node()})
	}
	call := EdgeKey{Source: a, Target: b, Kind: pkg.Calls}
	g.AddEvidence(call, Evidence{Basis: "first", Confidence: Constrained})
	g.AddEvidence(EdgeKey{Source: b, Target: b, Kind: pkg.Calls}, Evidence{Confidence: Exact})
	v := g.Topology()
	check := func(out, in []int) {
		t.Helper()
		if got := slices.Collect(v.Outgoing(a)); !slices.Equal(got, out) {
			t.Fatalf("out(a)=%v want %v", got, out)
		}
		if got := slices.Collect(v.Incoming(b)); !slices.Equal(got, in) {
			t.Fatalf("in(b)=%v want %v", got, in)
		}
		if got := slices.Collect(v.Outgoing(b)); !slices.Equal(got, []int{1}) {
			t.Fatalf("out(b)=%v", got)
		}
		if !slices.Contains(slices.Collect(v.Nodes()), c) {
			t.Fatal("lost isolate")
		}
		for _, ref := range []Ref{c, DocumentRef("absent")} {
			for range v.Outgoing(ref) {
				t.Fatal("unexpected outgoing edge")
			}
			for range v.Incoming(ref) {
				t.Fatal("unexpected incoming edge")
			}
		}
		for id := range v.Incoming(b) {
			if id != 0 {
				t.Fatalf("first edge=%d", id)
			}
			break
		}
	}
	check([]int{0}, []int{0, 1})
	if g.Index.topology != nil {
		t.Fatal("single traversal built an index")
	}
	if _, err := v.forward(ctx); err != nil {
		t.Fatal(err)
	}
	x := g.Index.topology
	if x.in != nil {
		t.Fatal("eager reverse index")
	}
	g.GrowEdges(42)
	if id := g.AddEvidence(call, Evidence{Basis: "second", Confidence: Exact}); id != 0 || len(g.Edges[id].Evidence) != 2 {
		t.Fatal("lost evidence")
	}
	call.Span = Span{Start: 5, End: 6}
	g.AddEvidence(call, Evidence{Basis: "parallel", Confidence: Exact})
	check([]int{0, 2}, []int{0, 1, 2})
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := v.Analyze(canceled); !errors.Is(err, context.Canceled) || g.Index.topology != x || x.in != nil {
		t.Fatal("canceled reverse index", err)
	}
	if err := v.Analyze(ctx); err != nil || g.Index.topology != x || x.in == nil {
		t.Fatal("expected reused outgoing index", err)
	}
	d := DeclarationRef("calls", 3)
	g.RegisterNode(Node{Node: d.Node()})
	g.AddEvidence(EdgeKey{Source: d, Target: b, Kind: pkg.Calls}, Evidence{Confidence: Exact})
	g.AddEvidence(EdgeKey{Source: a, Target: d, Kind: pkg.Calls}, Evidence{Confidence: Exact})
	if got := slices.Collect(v.Incoming(d)); !slices.Equal(got, []int{4}) {
		t.Fatal(got)
	}
	check([]int{0, 2, 4}, []int{0, 1, 2, 3})
	v.Release()
	v.Release()
	if err := v.Analyze(canceled); !errors.Is(err, context.Canceled) || g.Index.topology != nil {
		t.Fatal("canceled analysis", err)
	}
	check([]int{0, 2, 4}, []int{0, 1, 2, 3})
	rebuilt, err := g.Result.buildIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	g.Index = rebuilt
	if err := v.Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	check([]int{0, 2, 4}, []int{0, 1, 2, 3})
}

// +case=Forks acquire their own topology. A rejected relation never enters a row.
func TestTopologyFork(t *testing.T) {
	ctx := t.Context()
	source := NewSources(AnalysisScope{})
	a, b := DocumentRef("a"), DocumentRef("b")
	source.AddDocument(Facts{Path: a.Path})
	source.AddDocument(Facts{Path: b.Path})
	if err := source.Topology().Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	fork := source.ForkSources()
	fork.BeginAnalysis(Limits{Relations: 1})
	v := fork.Topology()
	if err := v.Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	fork.AddEvidence(EdgeKey{Source: a, Target: b, Kind: pkg.Imports}, Evidence{Confidence: Exact})
	fork.AddEvidence(EdgeKey{Source: b, Target: a, Kind: pkg.Imports}, Evidence{Confidence: Exact})
	if fork.Err() == nil || !slices.Equal(slices.Collect(v.Outgoing(a)), []int{0}) || len(slices.Collect(v.Incoming(a))) != 0 {
		t.Fatal("invalid fork after budget error")
	}
	if len(slices.Collect(source.Topology().Outgoing(a))) != 0 || len(slices.Collect(source.Topology().Incoming(b))) != 0 {
		t.Fatal("fork mutated source topology")
	}
}

// +case=A reverse walk uses the original edge IDs and the sources as peers.
// Only explicit bidirectional preparation retains its rows.
// +link=component://docs/resource.md#图视图与邻接索引
func TestTopologyTraversal(t *testing.T) {
	ctx := t.Context()
	g := NewGraph(AnalysisScope{}, Limits{})
	a, b, c := DocumentRef("a"), DocumentRef("b"), DocumentRef("c")
	for _, ref := range []Ref{a, b, c} {
		g.RegisterNode(Node{Node: ref.Node()})
	}
	for i, source := range []Ref{a, b, a} {
		g.AddEvidence(EdgeKey{Source: source, Target: b, Kind: pkg.Imports, Span: Span{Start: i, End: i + 1}}, Evidence{Confidence: Exact})
	}
	v := g.Topology()
	check := func(shared bool) {
		t.Helper()
		in, err := v.reverse(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if rows := g.Index.topology.in; (rows != nil) != shared || shared && rows != in.rows {
			t.Fatalf("unexpected reverse ownership, shared=%t", shared)
		}
		from, hasFrom := in.node(a)
		to, hasTo := in.node(b)
		if _, isolated := in.node(c); isolated || !hasFrom || !hasTo || from == to || in.size() != 2 {
			t.Fatal("expected numbers for the two connected endpoints")
		}
		var peers []int
		for id, peer := range in.edges(to) {
			if id != len(peers) {
				t.Fatalf("edge %d at position %d", id, len(peers))
			}
			peers = append(peers, peer)
		}
		if !slices.Equal(peers, []int{from, to, from}) {
			t.Fatal(peers)
		}
	}
	check(false)
	if err := v.Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	check(true)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := v.reverse(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal("cached walk ignored cancellation", err)
	}
}

// +case=A consumer can share both directions with the hierarchy without
// granting later contracts the role of a bound source clause.
func TestTopologyHierarchy(t *testing.T) {
	ctx := t.Context()
	g := NewGraph(AnalysisScope{}, Limits{})
	child, base := DeclarationRef("types", 0), DeclarationRef("types", 1)
	for _, ref := range []Ref{child, base} {
		g.RegisterNode(Node{Node: ref.Node()})
	}
	if err := g.IndexHierarchy(ctx); err != nil || g.Index.topology != nil {
		t.Fatal("empty hierarchy", err)
	}
	addClause(g, EdgeProof{Key: EdgeKey{Source: child, Target: base, Kind: pkg.Extends}})
	v := g.Topology()
	g.Preparation.DeclarationBases = map[Ref]string{base: "tool"}
	if err := g.IndexHierarchy(ctx); err != nil {
		t.Fatal(err)
	}
	if g.Preparation.DeclarationBases[child] != "tool" || g.Index.topology.in != nil {
		t.Fatal("expected one-pass reverse propagation")
	}
	v.Release()
	path, err := g.Resolution.Hierarchy.BasePath(ctx, child, base, func(int) error { return nil })
	if err != nil || len(path) != 1 || path[0].Key() != g.Edges[0].Key() || g.Index.topology == nil {
		t.Fatal("hierarchy failed to reacquire forward traversal", path, err)
	}
	if err := v.Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	reverse := g.Index.topology.in
	g.Preparation.DeclarationBases = map[Ref]string{base: "tool"}
	if err := g.IndexHierarchy(ctx); err != nil {
		t.Fatal(err)
	}
	if g.Preparation.DeclarationBases[child] != "tool" || g.Index.topology.in != reverse {
		t.Fatal("lost previously prepared incoming index")
	}
	g.AddEvidence(EdgeKey{Source: child, Target: base, Kind: pkg.Implements}, Evidence{Confidence: Exact})
	if got := slices.Collect(v.Incoming(base)); !slices.Equal(got, []int{0, 1}) {
		t.Fatal(got)
	}
	var clauses []int
	for id := range g.Resolution.Hierarchy.Clauses(child) {
		clauses = append(clauses, id)
	}
	if !slices.Equal(clauses, []int{0}) {
		t.Fatal(clauses)
	}
	g.FinishResolution()
	if g.Index.topology != nil {
		t.Fatal("retained topology after resolution")
	}
}
