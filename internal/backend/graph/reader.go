package graph

import (
	"context"
	"fmt"
	"iter"

	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg"
	"github.com/qiankunli/GoGraph/cypher"
)

// queryIndex borrows the published values. Dense IDs and adjacency live only
// for this snapshot. Relationship handles start at one to distinguish them from node references.
type queryIndex struct {
	graph              *Graph
	nodes              []string
	edges              []queryEdge
	outgoing, incoming [][]uint64
	engine             *graphstore.Engine
}

type queryEdge struct {
	from, to uint64
	fact     string
	kind     pkg.RelationKind
}

var _ cypher.GraphReader = (*queryIndex)(nil)

func (g *Graph) queryIndex(ctx context.Context) (*queryIndex, error) {
	g.cypherMu.Lock()
	defer g.cypherMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if g.cypherIndex != nil {
		return g.cypherIndex, nil
	}
	n := len(g.nodes)
	index := &queryIndex{
		graph: g, nodes: make([]string, 0, n),
		edges:    make([]queryEdge, 0, len(g.relations)+len(g.parents)),
		outgoing: make([][]uint64, n), incoming: make([][]uint64, n),
	}
	ids := make(map[string]uint64, n)
	for id := range g.nodes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ids[id] = uint64(len(index.nodes))
		index.nodes = append(index.nodes, id)
	}
	add := func(src, dst string, kind pkg.RelationKind, fact string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		from, ok1 := ids[src]
		to, ok2 := ids[dst]
		if !ok1 || !ok2 {
			return fmt.Errorf("missing endpoint for %s from %q to %q", kind, src, dst)
		}
		index.edges = append(index.edges, queryEdge{from: from, to: to, kind: kind, fact: fact})
		h := uint64(len(index.edges))
		index.outgoing[from] = append(index.outgoing[from], h)
		index.incoming[to] = append(index.incoming[to], h)
		return nil
	}
	for id, e := range g.relations {
		if err := add(e.Source, e.Target, e.Kind, id); err != nil {
			return nil, err
		}
	}
	for child, parent := range g.parents {
		if err := add(child, parent, pkg.LocatedIn, ""); err != nil {
			return nil, err
		}
	}
	for _, level := range []map[string]map[string][]string{g.levels.documents.outgoing, g.levels.directories.outgoing} {
		for src, targets := range level {
			for dst := range targets {
				if err := add(src, dst, pkg.DependsOn, ""); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	index.engine = graphstore.New(index, g.limits)
	g.cypherIndex = index
	return index, nil
}

func (s *queryIndex) Nodes() iter.Seq[uint64] {
	return func(yield func(uint64) bool) {
		for i := range s.nodes {
			if !yield(uint64(i)) {
				return
			}
		}
	}
}

func (s *queryIndex) Outgoing(id uint64) iter.Seq[cypher.Relationship] {
	return s.incident(id, s.outgoing)
}

func (s *queryIndex) Incoming(id uint64) iter.Seq[cypher.Relationship] {
	return s.incident(id, s.incoming)
}

func (s *queryIndex) incident(id uint64, rows [][]uint64) iter.Seq[cypher.Relationship] {
	return func(yield func(cypher.Relationship) bool) {
		if id >= uint64(len(rows)) {
			return
		}
		for _, h := range rows[id] {
			e := s.edges[h-1]
			if !yield(cypher.Relationship{ID: h, StartID: e.from, EndID: e.to, Type: string(e.kind)}) {
				return
			}
		}
	}
}

func (s *queryIndex) NodeLabels(id uint64) []string {
	return []string{string(s.graph.nodes[s.nodes[id]].Kind)}
}

func (s *queryIndex) relation(handle uint64) pkg.Relation {
	e := s.edges[handle-1]
	g := s.graph
	if e.fact != "" {
		return g.relations[e.fact].Relation(e.fact)
	}
	src, dst := s.nodes[e.from], s.nodes[e.to]
	if e.kind == pkg.LocatedIn {
		return g.locatedIn(src, dst)
	}
	proofs := g.levels.documents.outgoing[src][dst]
	if proofs == nil {
		proofs = g.levels.directories.outgoing[src][dst]
	}
	return dependency(identity.DependencyKey{Source: src, Target: dst}.ID(), src, dst, proofs, g.relations)
}
