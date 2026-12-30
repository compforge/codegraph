package gonum_test

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/graph/gonum"
	"github.com/compforge/codegraph/internal/ir"
	"gonum.org/v1/gonum/graph"
	"gonum.org/v1/gonum/graph/flow"
	"gonum.org/v1/gonum/graph/topo"
)

// +case=Only the body and loop header share an SCC. A second body is
// invisible to the dominator tree rooted at the first entry.
func TestControlFlowTopology(t *testing.T) {
	var cfg ir.ControlFlow
	entry := cfg.Entry()
	header := cfg.Next(entry)
	body, exit := cfg.Split(header, ir.Span{Start: 1, End: 3}, nil, true)
	cfg.Connect(body, header)
	cfg.Connect(header, body)
	other := cfg.Entry()
	view := ir.NewFlowGraph(cfg.Blocks)
	g := gonum.Directed[ir.ControlEdge]{Dense: gonum.Dense(len(cfg.Blocks)), View: view}
	if len(slices.Collect(view.Outgoing(header))) != 3 || g.From(int64(header)).Len() != 2 {
		t.Fatal("parallel branch topology")
	}
	if !g.HasEdgeBetween(1, 0) || g.HasEdgeFromTo(1, 0) || g.Edge(1, 0) != nil || g.Edge(0, 1).To().ID() != 1 {
		t.Fatal("edge orientation")
	}
	if g.Node(-1) != nil || g.Node(5) != nil || g.To(-1).Len() != 0 || g.From(5).Len() != 0 {
		t.Fatal("out-of-scope node")
	}
	parts := topo.TarjanSCC(g)
	if len(parts) != 4 {
		t.Fatal(parts)
	}
	for _, part := range parts {
		if len(part) == 2 {
			ids := []int64{part[0].ID(), part[1].ID()}
			slices.Sort(ids)
			if !slices.Equal(ids, []int64{int64(header), int64(body)}) {
				t.Fatal(ids)
			}
		}
	}
	dom := flow.Dominators(g.Node(int64(entry)), g)
	if dom.DominatorOf(int64(exit)).ID() != int64(header) || dom.DominatorOf(int64(other)) != nil {
		t.Fatal("incorrect dominators")
	}
	if err := view.Analyze(t.Context()); err != nil {
		t.Fatal(err)
	}
	pred := graph.NodesOf(g.To(int64(header)))
	view.Release()
	if len(pred) != 2 || pred[0].ID() != int64(entry) || pred[1].ID() != int64(body) {
		t.Fatal(pred)
	}
}
