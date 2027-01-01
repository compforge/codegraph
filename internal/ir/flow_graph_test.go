package ir

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// +case=Two branches can have the same endpoints but carry opposite guards.
// +link=component://docs/resource.md#图视图与邻接索引
func TestFlowGraphPredecessors(t *testing.T) {
	cond := Span{Start: 2, End: 9}
	yes := FlowEdge{To: 1, Condition: cond, Truth: true, Guard: &Guard{InstanceTest: InstanceTest{Positive: true}}}
	no := FlowEdge{To: 1, Condition: cond, Guard: &Guard{}}
	back := FlowEdge{To: 1}
	jump := FlowEdge{To: 0}
	g := NewFlowGraph([]BasicBlock{{Successors: []FlowEdge{yes, no}}, {Successors: []FlowEdge{back, jump}}, {}})
	if got := slices.Collect(g.Nodes()); !slices.Equal(got, []int{0, 1, 2}) {
		t.Fatal(got)
	}
	check := func() {
		t.Helper()
		want := []ControlEdge{{0, yes}, {0, no}, {1, back}}
		if got := slices.Collect(g.Incoming(0)); !slices.Equal(got, []ControlEdge{{1, jump}}) {
			t.Fatal(got)
		}
		if got := slices.Collect(g.Incoming(1)); !slices.Equal(got, want) {
			t.Fatal(got)
		}
		if got := slices.Collect(g.Outgoing(0)); !slices.Equal(got, want[:2]) {
			t.Fatal(got)
		}
		for _, id := range []int{-1, 2, 3} {
			if len(slices.Collect(g.Outgoing(id)))+len(slices.Collect(g.Incoming(id))) != 0 {
				t.Fatal(id)
			}
		}
		for e := range g.Incoming(1) {
			if e != want[0] {
				t.Fatal(e)
			}
			break
		}
	}
	check()
	if g.offsets != nil {
		t.Fatal("one-off read retained an index")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := g.Analyze(canceled); !errors.Is(err, context.Canceled) || g.offsets != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := g.Analyze(t.Context()); err != nil {
			t.Fatal(err)
		}
		check()
		first := &g.positions[0]
		if err := g.Analyze(t.Context()); err != nil || first != &g.positions[0] {
			t.Fatal("recomputed prepared index", err)
		}
		if err := g.Analyze(canceled); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		g.Release()
		g.Release()
		if g.offsets != nil || g.positions != nil {
			t.Fatal("retained index")
		}
		check()
	}
}

func TestFlowGraphIndexFailure(t *testing.T) {
	g := NewFlowGraph([]BasicBlock{{Successors: []FlowEdge{{To: 0}, {To: 1}}}})
	if err := g.Analyze(t.Context()); err == nil || g.offsets != nil || g.positions != nil {
		t.Fatal("published an invalid predecessor index", err)
	}
}

func BenchmarkFlowGraph(b *testing.B) {
	var cfg ControlFlow
	cfg.Entry()
	for i := 1; i < 1024; i++ {
		cfg.Next(i - 1)
	}
	g := NewFlowGraph(cfg.Blocks)
	b.Run("forward", func(b *testing.B) {
		for b.Loop() {
			for from := range g.Nodes() {
				for edge := range g.Outgoing(from) {
					if edge.To != from+1 {
						b.Fatal(edge)
					}
				}
			}
		}
	})
	b.Run("prepare-reverse", func(b *testing.B) {
		for b.Loop() {
			if err := g.Analyze(b.Context()); err != nil {
				b.Fatal(err)
			}
			g.Release()
		}
	})
}

// +case=An independent body keeps its document block IDs across index creation.
func TestFlowGraphBody(t *testing.T) {
	var cfg ControlFlow
	cfg.Next(cfg.Entry())
	first := cfg.Entry()
	second := cfg.Next(first)
	cfg.Connect(second, first)
	cfg.Entry()
	g := cfg.BodyGraph(1)
	if got := slices.Collect(g.Nodes()); !slices.Equal(got, []int{first, second}) {
		t.Fatal(got)
	}
	check := func() {
		t.Helper()
		got := slices.Collect(g.Incoming(first))
		if !slices.Equal(got, slices.Collect(g.Outgoing(second))) || len(got) != 1 || got[0].From != second || got[0].To != first {
			t.Fatal(got)
		}
		for _, at := range []int{first - 1, second + 1} {
			if len(slices.Collect(g.Incoming(at))) != 0 || len(slices.Collect(g.Outgoing(at))) != 0 {
				t.Fatalf("escaped body at %d", at)
			}
		}
	}
	check()
	if err := g.Analyze(t.Context()); err != nil {
		t.Fatal(err)
	}
	check()
	g.Release()
	cfg.Connect(first, first-1)
	if err := cfg.BodyGraph(1).Analyze(t.Context()); err == nil {
		t.Fatal("accepted edge crossing body boundary")
	}
}
