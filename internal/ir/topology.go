package ir

import (
	"context"
	"iter"
	"maps"

	"github.com/compforge/codegraph/pkg/graph"
	"github.com/compforge/codegraph/pkg/resource"
)

// Topology traverses recorded semantic edges by ordinal. The result owns
// the nodes, endpoints and proofs. Physical parents are exposed by EmitIndex.
// +link=component://docs/resource.md#图视图与邻接索引
type Topology struct {
	result *Result
	index  *Index
}

var (
	_ graph.Graph[Ref, int] = Topology{}
	_ resource.Analyzer     = Topology{}
	_ resource.Resource     = Topology{}
)

func (g *Graph) Topology() Topology { return Topology{&g.Result, &g.Index} }

func (t Topology) Nodes() iter.Seq[Ref]           { return maps.Keys(t.result.Nodes) }
func (t Topology) Outgoing(ref Ref) iter.Seq[int] { return t.incident(ref, false) }
func (t Topology) Incoming(ref Ref) iter.Seq[int] { return t.incident(ref, true) }

func (t Topology) incident(ref Ref, incoming bool) iter.Seq[int] {
	return func(yield func(int) bool) {
		x := t.index.topology
		if x != nil && (!incoming || x.in != nil) {
			if node, ok := x.nodes[ref]; ok {
				rows := x.out
				if incoming {
					rows = x.in
				}
				for id := range rows.edges(node) {
					if !yield(id) {
						return
					}
				}
			}
			return
		}
		for id := range t.result.Edges {
			e := &t.result.Edges[id]
			endpoint := e.Source
			if incoming {
				endpoint = e.Target
			}
			if endpoint == ref && !yield(id) {
				return
			}
		}
	}
}

// Node numbers are local to this index. Only connected endpoints need
// rows. Nodes() also enumerates isolates directly from the result.
type topologyIndex struct {
	nodes   map[Ref]int
	out, in *incidents
}

func (x *topologyIndex) node(ref Ref) int {
	if n, ok := x.nodes[ref]; ok {
		return n
	}
	n := len(x.nodes)
	x.nodes[ref] = n
	return n
}

func (x *topologyIndex) add(e *Edge, id int) {
	from, to := x.node(e.Source), x.node(e.Target)
	x.out.add(from, to, id)
	if x.in != nil {
		x.in.add(to, from, id)
	}
}

// One circular list per endpoint. The last edge links back to the first.
// Only last uses one-based IDs, reserving zero for an empty row.
type incidents struct {
	last  []int
	links []incident
}

type incident struct {
	next, peer int
}

func newIncidents(nodes, edges int) *incidents {
	return &incidents{last: make([]int, nodes), links: make([]incident, 0, edges)}
}

func (rows *incidents) add(node, peer, id int) {
	if node >= len(rows.last) {
		rows.last = append(rows.last, make([]int, node+1-len(rows.last))...)
	}
	first := id
	if last := rows.last[node] - 1; last >= 0 {
		first = rows.links[last].next
		rows.links[last].next = id
	}
	rows.links = append(rows.links, incident{next: first, peer: peer})
	rows.last[node] = id + 1
}

// edges yields the edge ordinal and the local number of the opposite endpoint.
func (rows *incidents) edges(node int) iter.Seq2[int, int] {
	return func(yield func(int, int) bool) {
		if node >= len(rows.last) || rows.last[node] == 0 {
			return
		}
		last := rows.last[node] - 1
		for id := rows.links[last].next; ; id = rows.links[id].next {
			if !yield(id, rows.links[id].peer) || id == last {
				return
			}
		}
	}
}

// +spec=Each direction follows edge order, including parallel sites and
// self-loops. Cancellation leaves previously prepared directions intact.
// +link=component://docs/resource.md#图视图与邻接索引
func (t Topology) Analyze(ctx context.Context) error { return t.prepare(ctx, true) }

func (t Topology) prepare(ctx context.Context, both bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	x := t.index.topology
	edges := t.result.Edges
	if x == nil {
		n := min(len(t.result.Nodes), 2*len(edges))
		x = &topologyIndex{nodes: make(map[Ref]int, n), out: newIncidents(n, len(edges))}
		if both {
			x.in = newIncidents(n, len(edges))
		}
		for id := range edges {
			if err := ctx.Err(); err != nil {
				return err
			}
			x.add(&edges[id], id)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		t.index.topology = x
	} else if both && x.in == nil {
		in, err := x.reverse(ctx, edges)
		if err != nil {
			return err
		}
		x.in = in
	}
	return nil
}

// A one-pass reverse walk can borrow existing rows or build temporary
// ones without changing which directions the shared index maintains.
func (x *topologyIndex) reverse(ctx context.Context, edges []Edge) (*incidents, error) {
	if err := ctx.Err(); err != nil || x.in != nil {
		return x.in, err
	}
	in := newIncidents(len(x.nodes), len(edges))
	for id := range edges {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		in.add(x.out.links[id].peer, x.nodes[edges[id].Source], id)
	}
	return in, ctx.Err()
}

func (t Topology) Release() { t.index.topology = nil }
