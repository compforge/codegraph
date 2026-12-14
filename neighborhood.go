package codegraph

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// DependencyDirection follows the stored dependency or walks toward its source.
// Edges and proofs always retain the stored direction.
type DependencyDirection string

const (
	Dependencies DependencyDirection = ""
	Dependents   DependencyDirection = "dependents"
)

// NeighborhoodOptions finds dependencies around explicit seed IDs. Nil or empty
// Seeds produces an empty result. File and directory queries also accept symbols
// as precise starting points. MaxHops defaults to one original relation.
type NeighborhoodOptions struct {
	Seeds       []string
	Direction   DependencyDirection
	SourceKinds []RelationKind
	MaxHops     int
}

// SymbolNeighborhood discovers declarations related by semantic dependencies.
func (g *Graph) SymbolNeighborhood(ctx context.Context, opts NeighborhoodOptions) (*SymbolGraph, error) {
	return queryNeighborhood(ctx, g, opts, &g.levels.symbols)
}

// DocumentNeighborhood discovers files and retains the original dependency paths.
func (g *Graph) DocumentNeighborhood(ctx context.Context, opts NeighborhoodOptions) (*DocumentGraph, error) {
	return queryNeighborhood(ctx, g, opts, &g.levels.documents)
}

// DirectoryNeighborhood reports dependencies at the directory of each endpoint.
func (g *Graph) DirectoryNeighborhood(ctx context.Context, opts NeighborhoodOptions) (*DirectoryGraph, error) {
	return queryNeighborhood(ctx, g, opts, &g.levels.directories)
}

type neighborhoodQuery[N, R ~string] struct {
	*projectionQuery[N, R]
	reverse bool
	hops    int
	nodes   map[string]bool
	view    *pkg.Projection[N, R]
}

func queryNeighborhood[N, R ~string](ctx context.Context, g *Graph, opts NeighborhoodOptions, index *graphLevel[N, R]) (*pkg.Projection[N, R], error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Direction != Dependencies && opts.Direction != Dependents {
		return nil, fmt.Errorf("neighborhood: unknown direction %q", opts.Direction)
	}
	if err := g.validateProjection(index.level, opts.SourceKinds, opts.MaxHops); err != nil {
		return nil, err
	}
	for _, kind := range opts.SourceKinds {
		if !kind.IsDependency() {
			return nil, fmt.Errorf("neighborhood: %q is not a dependency", kind)
		}
	}
	q := neighborhoodQuery[N, R]{
		projectionQuery: &projectionQuery[N, R]{
			graph: g, index: index, opts: ProjectionOptions{SourceKinds: opts.SourceKinds},
			edges: make(map[projectionKey[R]]*pkg.ProjectedEdge[R]),
		},
		reverse: opts.Direction == Dependents, hops: max(1, opts.MaxHops),
		nodes: make(map[string]bool), view: &pkg.Projection[N, R]{Snapshot: g.snapshot},
	}
	if err := q.charge(q.view); err != nil {
		return nil, err
	}
	seeds := make(map[string]string, len(opts.Seeds))
	for _, id := range opts.Seeds {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		endpoint := id
		if index.nodes[id] == "" && g.levels.symbols.nodes[id] != "" {
			endpoint = q.endpoint(id)
		}
		if index.nodes[endpoint] == "" {
			return nil, fmt.Errorf("neighborhood: unknown seed %q at this level", id)
		}
		seeds[id] = endpoint
		if err := q.addNode(endpoint); err != nil {
			return nil, err
		}
	}
	for id, endpoint := range seeds {
		if id != endpoint {
			// A seed covering the whole file or directory already discovers
			// its neighbors. Keep symbol proofs only for symbol-scoped seeds.
			if _, whole := seeds[endpoint]; !whole {
				if err := q.follow(ctx, endpoint, q.adjacent(id), nil); err != nil {
					return nil, err
				}
			}
		} else if err := q.start(ctx, id); err != nil {
			return nil, err
		}
	}
	return q.finish(ctx, q.view)
}

func (q *neighborhoodQuery[N, R]) start(ctx context.Context, seed string) error {
	if q.reverse {
		return q.follow(ctx, seed, q.index.incoming[seed], nil)
	}
	for _, ids := range q.index.outgoing[seed] {
		if err := q.follow(ctx, seed, ids, nil); err != nil {
			return err
		}
	}
	return nil
}

func (q *neighborhoodQuery[N, R]) adjacent(id string) []string {
	if q.reverse {
		return q.graph.levels.dependents[id]
	}
	return q.graph.levels.dependencies[id]
}

func (q *neighborhoodQuery[N, R]) from(r Relation) string {
	if q.reverse {
		return r.Target
	}
	return r.Source
}

func (q *neighborhoodQuery[N, R]) to(r Relation) string {
	if q.reverse {
		return r.Source
	}
	return r.Target
}

// +spec=Continue along the original dependency at the actual intermediate declaration even when the result groups endpoints by file or directory.
// +link=component://docs/query.md
func (q *neighborhoodQuery[N, R]) follow(ctx context.Context, seed string, ids []string, path []Relation) error {
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := q.graph.relations[id]
		if !r.Kind.IsDependency() || !q.index.level.accepts(r.Kind) || !q.accepts(r.Kind) {
			continue
		}
		next := q.to(r)
		self := q.from(r) == next
		if len(path) > 0 && self || slices.ContainsFunc(path, func(step Relation) bool { return q.from(step) == next }) {
			continue
		}
		proof := append(path, r)
		endpoint := q.endpoint(next)
		if q.index.nodes[endpoint] != "" && (seed != endpoint || q.index.level == symbolLevel) {
			if err := q.record(seed, endpoint, proof); err != nil {
				return err
			}
		}
		if !self && len(proof) < q.hops && q.graph.levels.symbols.nodes[next] != "" {
			if err := q.follow(ctx, seed, q.adjacent(next), proof); err != nil {
				return err
			}
		}
	}
	return nil
}

func (q *neighborhoodQuery[N, R]) record(seed, endpoint string, proof []Relation) error {
	if err := q.addNode(endpoint); err != nil {
		return err
	}
	kind := q.index.dependency
	if q.index.level == symbolLevel && len(proof) == 1 {
		kind = R(proof[0].Kind)
	}
	if q.reverse {
		forward := slices.Clone(proof)
		slices.Reverse(forward)
		return q.add(endpoint, seed, kind, forward)
	}
	return q.add(seed, endpoint, kind, proof)
}

func (q *neighborhoodQuery[N, R]) addNode(id string) error {
	if q.nodes[id] {
		return nil
	}
	node := pkg.ProjectedNode[N]{ID: id, Kind: q.index.nodes[id]}
	if err := q.charge(node); err != nil {
		return err
	}
	q.nodes[id] = true
	q.view.Nodes = append(q.view.Nodes, node)
	return nil
}
