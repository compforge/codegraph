package codegraph

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// ProjectionOptions selects endpoints by ID at the requested level. Nil selects
// all, an empty slice selects none. SourceKinds filters original relations, including
// the evidence for depends_on. MaxHops defaults to one.
type ProjectionOptions struct {
	Endpoints   []string
	SourceKinds []RelationKind
	MaxHops     int
}

// SymbolGraph shows declarations, their direct relationships and recursion.
// A multi-hop path proves a dependency, never a direct call or type contract.
func (g *Graph) SymbolGraph(ctx context.Context, opts ProjectionOptions) (*SymbolGraph, error) {
	return projectGraph(ctx, g, opts, &g.levels.symbols)
}

// DocumentGraph returns cross-file dependencies and file-to-file symlinks.
func (g *Graph) DocumentGraph(ctx context.Context, opts ProjectionOptions) (*DocumentGraph, error) {
	return projectGraph(ctx, g, opts, &g.levels.documents)
}

// DirectoryGraph separates directory dependency and parent edges.
func (g *Graph) DirectoryGraph(ctx context.Context, opts ProjectionOptions) (*DirectoryGraph, error) {
	return projectGraph(ctx, g, opts, &g.levels.directories)
}

// +spec=Only continuous source dependencies prove a path. Sharing a document or directory cannot connect unrelated symbols.
// +link=component://docs/query.md
func projectGraph[N, R ~string](ctx context.Context, g *Graph, opts ProjectionOptions, index *graphLevel[N, R]) (*pkg.Projection[N, R], error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := g.validateProjection(index.level, opts.SourceKinds, opts.MaxHops); err != nil {
		return nil, err
	}
	view := &pkg.Projection[N, R]{Snapshot: g.snapshot}
	selected := make(map[string]bool, len(opts.Endpoints))
	if opts.Endpoints == nil {
		for id, kind := range index.nodes {
			view.Nodes = append(view.Nodes, pkg.ProjectedNode[N]{ID: id, Kind: kind})
		}
	} else {
		for _, id := range opts.Endpoints {
			kind, ok := index.nodes[id]
			if !ok {
				return nil, fmt.Errorf("projection: unknown endpoint %q at this level", id)
			}
			if !selected[id] {
				selected[id] = true
				view.Nodes = append(view.Nodes, pkg.ProjectedNode[N]{ID: id, Kind: kind})
			}
		}
	}
	q := projectionQuery[N, R]{graph: g, opts: opts, index: index, selected: selected, edges: make(map[projectionKey[R]]*pkg.ProjectedEdge[R])}
	if err := q.charge(view); err != nil {
		return nil, err
	}
	for _, node := range view.Nodes {
		if err := q.collect(ctx, node.ID); err != nil {
			return nil, err
		}
	}
	return q.finish(ctx, view)
}

func (g *Graph) validateProjection(level projectionLevel, kinds []RelationKind, hops int) error {
	if hops < 0 {
		return fmt.Errorf("projection: negative hop limit")
	}
	if hops > g.limits.Hops {
		return fmt.Errorf("projection hops: %w", ErrQueryBudget)
	}
	for _, kind := range kinds {
		if !level.accepts(kind) {
			return fmt.Errorf("projection: unsupported relation %q at this level", kind)
		}
	}
	return nil
}

func (q *projectionQuery[N, R]) finish(ctx context.Context, view *pkg.Projection[N, R]) (*pkg.Projection[N, R], error) {
	slices.SortFunc(view.Nodes, func(a, b pkg.ProjectedNode[N]) int { return cmp.Compare(a.ID, b.ID) })
	for _, e := range q.edges {
		slices.SortFunc(e.Paths, compareProofs)
		view.Edges = append(view.Edges, *e)
	}
	slices.SortFunc(view.Edges, func(a, b pkg.ProjectedEdge[R]) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.Target, b.Target), cmp.Compare(a.Kind, b.Kind))
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return view, nil
}

func compareProofs(a, b []Relation) int {
	if d := cmp.Compare(len(a), len(b)); d != 0 {
		return d
	}
	return slices.CompareFunc(a, b, func(x, y Relation) int { return cmp.Compare(x.ID, y.ID) })
}

type projectionKey[R ~string] struct {
	source, target string
	kind           R
}

type projectionQuery[N, R ~string] struct {
	graph    *Graph
	opts     ProjectionOptions
	index    *graphLevel[N, R]
	selected map[string]bool
	edges    map[projectionKey[R]]*pkg.ProjectedEdge[R]
	count    int
	size     int64
}

func (q *projectionQuery[N, R]) accepts(kind RelationKind) bool {
	return len(q.opts.SourceKinds) == 0 || slices.Contains(q.opts.SourceKinds, kind)
}

func (q *projectionQuery[N, R]) collect(ctx context.Context, source string) error {
	for edge, ids := range q.index.outgoing[source] {
		if err := ctx.Err(); err != nil {
			return err
		}
		direct := q.opts.Endpoints == nil || q.selected[edge.target]
		if !direct && q.opts.MaxHops < 2 {
			continue
		}
		for _, id := range ids {
			r := q.graph.relations[id]
			if !q.accepts(r.Kind) {
				continue
			}
			if direct {
				if err := q.add(source, edge.target, edge.kind, []Relation{r}); err != nil {
					return err
				}
			} else if r.Kind.IsDependency() && q.graph.levels.symbols.nodes[r.Target] != "" {
				if err := q.walk(ctx, source, r.Target, []Relation{r}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (q *projectionQuery[N, R]) endpoint(id string) string {
	switch q.index.level {
	case symbolLevel:
		return id
	case directoryLevel:
		return q.graph.levels.parent[q.graph.documentEndpoint(id)]
	default:
		return q.graph.documentEndpoint(id)
	}
}

// Continue only along original dependencies from the actual intermediate
// declaration. A coarse edge alone cannot establish a second hop.
func (q *projectionQuery[N, R]) walk(ctx context.Context, source, current string, path []Relation) error {
	for _, rid := range q.graph.levels.dependencies[current] {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := q.graph.relations[rid]
		if !q.index.level.accepts(r.Kind) || !q.accepts(r.Kind) {
			continue
		}
		target := q.endpoint(r.Target)
		if q.selected[target] {
			if source != target || q.index.level == symbolLevel {
				if err := q.add(source, target, q.index.dependency, append(path, r)); err != nil {
					return err
				}
			}
			continue
		}
		if len(path)+1 >= q.opts.MaxHops || q.graph.levels.symbols.nodes[r.Target] == "" {
			continue
		}
		if r.Target == current || slices.ContainsFunc(path, func(step Relation) bool { return step.Source == r.Target }) {
			continue
		}
		if err := q.walk(ctx, source, r.Target, append(path, r)); err != nil {
			return err
		}
	}
	return nil
}

func (q *projectionQuery[N, R]) charge(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	q.size += int64(len(data)) + 1
	if q.size > q.graph.limits.Bytes {
		return fmt.Errorf("projection bytes: %w", ErrQueryBudget)
	}
	return nil
}

func (q *projectionQuery[N, R]) add(source, target string, kind R, path []Relation) error {
	if q.count >= q.graph.limits.Rows {
		return fmt.Errorf("projection paths: %w", ErrQueryBudget)
	}
	key := projectionKey[R]{source, target, kind}
	edge := q.edges[key]
	if edge == nil {
		edge = &pkg.ProjectedEdge[R]{Source: source, Target: target, Kind: kind}
		if err := q.charge(edge); err != nil {
			return err
		}
		q.edges[key] = edge
	}
	if err := q.charge(path); err != nil {
		return err
	}
	proof := make([]Relation, len(path))
	for i, step := range path {
		proof[i] = cloneRelation(step)
	}
	edge.Paths = append(edge.Paths, proof)
	q.count++
	return nil
}
