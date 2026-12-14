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
	return projectGraph(ctx, g, opts, projectionSchema[SymbolKind, SymbolRelationKind]{
		node: func(n Node) SymbolKind {
			if isSymbol(n) {
				return SymbolKind(n.Kind)
			}
			return ""
		},
		native:     map[RelationKind]SymbolRelationKind{Encloses: SymbolEncloses, Contains: SymbolContains},
		dependency: SymbolDependsOn,
		level:      symbolLevel,
	})
}

// DocumentGraph groups dependencies by source file and includes direct symlink
// references between documents. Links to directories remain in the source graph.
func (g *Graph) DocumentGraph(ctx context.Context, opts ProjectionOptions) (*DocumentGraph, error) {
	return projectGraph(ctx, g, opts, projectionSchema[DocumentKind, DocumentRelationKind]{
		node: func(n Node) DocumentKind {
			switch {
			case n.Kind != DocumentNodeKind:
				return ""
			case n.Symlink != "":
				return DocumentSymlink
			case n.Gitlink != "":
				return DocumentGitlink
			default:
				return DocumentFile
			}
		},
		native:     map[RelationKind]DocumentRelationKind{LinksTo: DocumentLinksTo},
		dependency: DocumentDependsOn,
		level:      documentLevel,
	})
}

// DirectoryGraph uses immediate directory membership, independently of language
// namespaces. Parent edges and dependencies remain distinct.
func (g *Graph) DirectoryGraph(ctx context.Context, opts ProjectionOptions) (*DirectoryGraph, error) {
	return projectGraph(ctx, g, opts, projectionSchema[DirectoryKind, DirectoryRelationKind]{
		node: func(n Node) DirectoryKind {
			if n.Kind == DirectoryNodeKind {
				return DirectoryVertex
			}
			return ""
		},
		native:     map[RelationKind]DirectoryRelationKind{InDirectory: DirectoryInDirectory},
		dependency: DirectoryDependsOn,
		level:      directoryLevel,
	})
}

type projectionLevel uint8

const (
	symbolLevel projectionLevel = iota
	documentLevel
	directoryLevel
)

type projectionSchema[N, R ~string] struct {
	node       func(Node) N
	native     map[RelationKind]R
	dependency R
	level      projectionLevel
}

func (s projectionSchema[N, R]) accepts(kind RelationKind) bool {
	if s.native[kind] != "" {
		return true
	}
	if s.level == symbolLevel {
		// Alias chains and resource links require a binding item or document endpoint.
		switch kind {
		case Calls, Reads, Writes, UsesType, Captures, Extends, Implements, Overrides:
			return true
		}
		return false
	}
	return kind.IsDependency()
}

// +spec=Only continuous source dependencies prove a path. Sharing a document or directory cannot connect unrelated symbols.
// +link=component://docs/usage.md
func projectGraph[N, R ~string](ctx context.Context, g *Graph, opts ProjectionOptions, schema projectionSchema[N, R]) (*pkg.Projection[N, R], error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.MaxHops < 0 {
		return nil, fmt.Errorf("projection: negative hop limit")
	}
	if opts.MaxHops > g.limits.Hops {
		return nil, fmt.Errorf("projection hops: %w", ErrQueryBudget)
	}
	for _, kind := range opts.SourceKinds {
		if !schema.accepts(kind) {
			return nil, fmt.Errorf("projection: unsupported relation %q at this level", kind)
		}
	}
	selected := make(map[string]bool)
	for _, id := range opts.Endpoints {
		if n, ok := g.nodes[id]; !ok || schema.node(n) == "" {
			return nil, fmt.Errorf("projection: unknown endpoint %q at this level", id)
		}
		selected[id] = true
	}
	view := &pkg.Projection[N, R]{Snapshot: g.snapshot}
	for id, n := range g.nodes {
		if kind := schema.node(n); kind != "" && (opts.Endpoints == nil || selected[id]) {
			view.Nodes = append(view.Nodes, pkg.ProjectedNode[N]{ID: id, Kind: kind})
			selected[id] = true
		}
	}
	slices.SortFunc(view.Nodes, func(a, b pkg.ProjectedNode[N]) int { return cmp.Compare(a.ID, b.ID) })
	q := projectionQuery[N, R]{
		graph: g, opts: opts, schema: schema, selected: selected,
		outgoing: make(map[string][]string), parent: make(map[string]string),
		edges: make(map[projectionKey[R]]*pkg.ProjectedEdge[R]),
	}
	if err := q.charge(view); err != nil {
		return nil, err
	}
	if err := q.collect(ctx); err != nil {
		return nil, err
	}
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
	schema   projectionSchema[N, R]
	selected map[string]bool
	outgoing map[string][]string
	parent   map[string]string
	edges    map[projectionKey[R]]*pkg.ProjectedEdge[R]
	count    int
	size     int64
}

func (q *projectionQuery[N, R]) collect(ctx context.Context) error {
	for id, r := range q.graph.relations {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Membership is needed to locate dependencies even when filtered from output.
		if q.schema.level == directoryLevel && r.Kind == InDirectory {
			q.parent[r.Source] = r.Target
		}
		if !q.schema.accepts(r.Kind) || (len(q.opts.SourceKinds) > 0 && !slices.Contains(q.opts.SourceKinds, r.Kind)) {
			continue
		}
		if r.Kind.IsDependency() {
			q.outgoing[r.Source] = append(q.outgoing[r.Source], id)
		} else if kind := q.schema.native[r.Kind]; kind != "" && q.selected[r.Source] && q.selected[r.Target] {
			if err := q.add(r.Source, r.Target, kind, []Relation{r}); err != nil {
				return err
			}
		}
	}
	for id := range q.outgoing {
		if source := q.endpoint(id); q.selected[source] {
			if err := q.walk(ctx, source, id, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func (q *projectionQuery[N, R]) endpoint(id string) string {
	if q.schema.level == symbolLevel {
		return id
	}
	n := q.graph.nodes[id]
	if n.Kind != DocumentNodeKind {
		if n.Location == nil {
			return ""
		}
		id = DocumentID(n.Location.Path)
	}
	if q.schema.level == directoryLevel {
		return q.parent[id]
	}
	return id
}

// Stop at the first selected endpoint. Only unselected declarations can extend
// a path. Native links and containment never become dependency hops.
func (q *projectionQuery[N, R]) walk(ctx context.Context, source, current string, path []Relation) error {
	for _, rid := range q.outgoing[current] {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := q.graph.relations[rid]
		target := q.endpoint(r.Target)
		if q.selected[target] {
			if source == target && q.schema.level != symbolLevel {
				continue
			}
			kind := q.schema.dependency
			if q.schema.level == symbolLevel && len(path) == 0 {
				kind = R(r.Kind)
			}
			if err := q.add(source, target, kind, append(path, r)); err != nil {
				return err
			}
			continue
		}
		if len(path)+1 >= q.opts.MaxHops || !isSymbol(q.graph.nodes[r.Target]) {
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
