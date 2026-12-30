package ir

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// +case=Two sites with the same projected endpoints keep distinct edge IDs
// before preparation, after preparation and after the borrowed index is released.
// +link=component://docs/resource.md#图视图与邻接索引
func TestAdjacencyLifetime(t *testing.T) {
	edges := []ProjectedEdge{{0, 1, 2}, {1, 1, 3}, {0, 1, 7}, {1, 0, 8}}
	g := NewAdjacency(3, edges)
	check := func() {
		t.Helper()
		if got := slices.Collect(g.Nodes()); !slices.Equal(got, []int{0, 1, 2}) {
			t.Fatal(got)
		}
		if got := slices.Collect(g.Incoming(1)); !slices.Equal(got, edges[:3]) {
			t.Fatal(got)
		}
		if got := slices.Collect(g.Outgoing(0)); !slices.Equal(got, []ProjectedEdge{edges[0], edges[2]}) {
			t.Fatal(got)
		}
		if got := slices.Collect(g.Incoming(0)); !slices.Equal(got, edges[3:]) {
			t.Fatal(got)
		}
		for _, id := range []int{-1, 2, 3} {
			if len(slices.Collect(g.Incoming(id)))+len(slices.Collect(g.Outgoing(id))) != 0 {
				t.Fatal(id)
			}
		}
		for e := range g.Incoming(1) {
			if e != edges[0] {
				t.Fatal(e)
			}
			break
		}
	}
	check()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := g.Analyze(ctx); !errors.Is(err, context.Canceled) || g.out.offsets != nil || g.in.offsets != nil {
		t.Fatal("canceled analysis", err)
	}
	if err := g.analyzeOutgoing(t.Context()); err != nil || g.in.offsets != nil || g.out.offsets == nil {
		t.Fatal("outgoing index", err)
	}
	check()
	forward := &g.out.positions[0]
	if err := g.Analyze(ctx); !errors.Is(err, context.Canceled) || g.in.offsets != nil || forward != &g.out.positions[0] {
		t.Fatal("canceled reverse analysis", err)
	}
	if err := g.Analyze(t.Context()); err != nil || forward != &g.out.positions[0] {
		t.Fatal("rebuilt existing outgoing rows", err)
	}
	for range 2 {
		if err := g.Analyze(t.Context()); err != nil {
			t.Fatal(err)
		}
		check()
		first := &g.out.positions[0]
		if err := g.Analyze(t.Context()); err != nil || first != &g.out.positions[0] {
			t.Fatal("index not reused", err)
		}
		if err := g.Analyze(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		g.Release()
		g.Release()
		if g.out.offsets != nil || g.in.offsets != nil {
			t.Fatal("retained index")
		}
		check()
	}
}

func TestAdjacencyInvalidProjection(t *testing.T) {
	for _, invalid := range []ProjectedEdge{{-1, 0, 1}, {0, 2, 1}} {
		g := NewAdjacency(2, []ProjectedEdge{{0, 1, 0}, invalid})
		if err := g.Analyze(t.Context()); err == nil || g.out.offsets != nil || g.in.offsets != nil {
			t.Fatal("published an incomplete adjacency index", invalid, err)
		}
	}
}
