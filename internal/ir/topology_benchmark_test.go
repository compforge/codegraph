package ir

import (
	"testing"

	"github.com/FlavioCFOliveira/GoGraph/graph/adjlist"
)

// Each direction must return the edge ID at every site, including parallel
// edges and self-loops. InNeighbours returns distinct predecessors only,
// so the comparison uses a second forward list with reversed endpoints.
func BenchmarkTopology(b *testing.B) {
	const count = 4096
	refs := make([]Ref, count)
	edges := make([]Edge, 0, 2*count)
	for i := range refs {
		refs[i] = DeclarationRef("types.ts", i)
		for range 2 {
			edges = append(edges, Edge{Edge: refs[i].To(refs[i/4])})
		}
	}
	build := func(b *testing.B) (*adjlist.AdjList[Ref, int], *adjlist.AdjList[Ref, int]) {
		out := adjlist.New[Ref, int](adjlist.Config{})
		in := adjlist.New[Ref, int](adjlist.Config{})
		out.BeginExclusiveBuild()
		in.BeginExclusiveBuild()
		for id := range edges {
			e := &edges[id]
			if err := out.AddEdge(e.Source, e.Target, id); err != nil {
				b.Fatal(err)
			}
			if err := in.AddEdge(e.Target, e.Source, id); err != nil {
				b.Fatal(err)
			}
		}
		out.EndExclusiveBuild()
		in.EndExclusiveBuild()
		return out, in
	}
	b.Run("GoGraph/build", func(b *testing.B) {
		for b.Loop() {
			build(b)
		}
	})
	out, in := build(b)
	b.Run("GoGraph/walk", func(b *testing.B) {
		for b.Loop() {
			sum := 0
			for _, ref := range refs {
				for _, id := range out.Neighbours(ref) {
					sum += id
				}
				for _, id := range in.Neighbours(ref) {
					sum += id
				}
			}
			if sum != len(edges)*(len(edges)-1) {
				b.Fatal(sum)
			}
		}
	})
	nodes := make(map[Ref]Node, len(refs))
	for _, r := range refs {
		nodes[r] = Node{Node: r.Node()}
	}
	g := &Graph{Result: Result{Nodes: nodes, Edges: edges}}
	topology := g.Topology()
	b.Run("IR/build", func(b *testing.B) {
		for b.Loop() {
			topology.Release()
			if err := topology.Analyze(b.Context()); err != nil {
				b.Fatal(err)
			}
		}
	})
	if err := topology.Analyze(b.Context()); err != nil {
		b.Fatal(err)
	}
	b.Run("IR/walk", func(b *testing.B) {
		for b.Loop() {
			sum := 0
			for _, ref := range refs {
				for id := range topology.Outgoing(ref) {
					sum += id
				}
				for id := range topology.Incoming(ref) {
					sum += id
				}
			}
			if sum != len(edges)*(len(edges)-1) {
				b.Fatal(sum)
			}
		}
	})
}
