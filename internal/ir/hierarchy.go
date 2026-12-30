package ir

import (
	"context"
	"fmt"
	"iter"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// ContractEdge anchors the relation at the implementing name and its proof at the contract.
func (x *Index) ContractEdge(source, target Ref, kind pkg.RelationKind, basis string, confidence Confidence) Edge {
	return Edge{Edge: source.To(target), RelationKind: kind, Basis: basis, Confidence: confidence,
		Path: source.Path, Span: x.Files[source.Path].Declarations[source.Declaration].NameSpan,
		Evidence: []Evidence{{Basis: basis, Confidence: confidence, Location: x.Nodes[target].NameLocation}}}
}

// HeritageEdge identifies the same source clause during binding, lookup and finalization.
func (site UseSite) HeritageEdge(path string, span Span, b UseBinding) Edge {
	return Edge{Edge: SourceRef(path, site.Owner).To(b.Target), RelationKind: site.Form,
		Path: path, Span: span, Basis: b.Basis, Confidence: b.Confidence}
}

// TypeHierarchy projects explicit clauses onto local node numbers.
// +spec=Only a bound source clause can introduce a base. Method contracts
// added later can have the same relation kind, including after resume.
// +link=component://docs/ir/README.md#恢复依赖分析
type TypeHierarchy struct {
	index *Index
	nodes map[Ref]int
	graph Adjacency
}

func (g *Graph) clauseIDs(ctx context.Context) ([]int, error) {
	clauses := 0
	for _, uses := range g.Uses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		clauses += len(uses)
	}
	ids := make([]int, 0, clauses)
	next := 0
	for path, uses := range g.Uses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f := g.Index.Files[path]
		for i := range uses {
			u := &uses[i]
			if !u.IsHeritage() {
				continue
			}
			if !u.validSyntax(&f) {
				return nil, fmt.Errorf("%s: invalid type clause %d", path, u.Ordinal)
			}
			for _, b := range u.Bindings {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				// Binding normally appends a document's clauses consecutively.
				// Verify identity even on this fast path. Reordered and shared
				// edges still resolve through the canonical edge table.
				edge := u.HeritageEdge(path, f.TypeRelations[u.Ordinal].Span, b)
				if next >= len(g.Index.Edges) || g.Index.Edges[next].Key() != edge.Key() {
					id, ok := g.Index.EdgeID(edge)
					if !ok {
						return nil, fmt.Errorf("%s: missing edge for type clause %d", path, u.Ordinal)
					}
					next = id
				}
				ids = append(ids, next)
				next++
			}
		}
	}
	// Multiple proofs can refer to one edge. Keep distinct sites in edge order.
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func (g *Graph) typeHierarchy(ctx context.Context) (*TypeHierarchy, error) {
	ids, err := g.clauseIDs(ctx)
	if err != nil {
		return nil, err
	}
	h := &TypeHierarchy{index: g.Index}
	if len(ids) == 0 {
		return h, ctx.Err()
	}
	h.nodes = make(map[Ref]int, len(ids)+1)
	node := func(ref Ref) int {
		id, ok := h.nodes[ref]
		if !ok {
			id = len(h.nodes)
			h.nodes[ref] = id
		}
		return id
	}
	edges := make([]ProjectedEdge, len(ids))
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e := &g.Index.Edges[id]
		edges[i] = ProjectedEdge{From: node(e.Source), To: node(e.Target), EdgeID: id}
	}
	h.graph = Adjacency{nodes: len(h.nodes), edges: edges}
	if err := h.graph.analyzeOutgoing(ctx); err != nil {
		return nil, err
	}
	return h, nil
}

func (g *Graph) IndexHierarchy(ctx context.Context) error {
	h, err := g.typeHierarchy(ctx)
	if err != nil {
		return err
	}
	if len(h.nodes) > 0 && len(g.Preparation.DeclarationBases) > 0 {
		if err := h.inheritDeclarations(ctx, g.Preparation.DeclarationBases); err != nil {
			return err
		}
	}
	g.Resolution.Hierarchy = h
	return nil
}

func (h *TypeHierarchy) Clauses(owner Ref) iter.Seq2[int, Edge] {
	return func(yield func(int, Edge) bool) {
		node, ok := h.nodes[owner]
		if !ok {
			return
		}
		for step := range h.graph.Outgoing(node) {
			if !yield(step.EdgeID, h.index.Edges[step.EdgeID]) {
				return
			}
		}
	}
}

type MethodTarget struct {
	BindingTarget
	Inherited bool
}

// +why=`Direct methods stop lookup on that inheritance branch; multiple base branches remain candidates without runtime MRO proof`
func (h *TypeHierarchy) Lookup(ctx context.Context, roots []BindingTarget, name string, eligible func(Ref) bool, limit int) ([]MethodTarget, error) {
	return h.LookupMember(ctx, roots, name, func(r Ref) bool {
		return h.index.Files[r.Path].Declarations[r.Declaration].Kind == "method" && eligible(r)
	}, limit)
}

// LookupMember follows direct aliases and bound bases. A matching
// declaration stops the search on its branch.
func (h *TypeHierarchy) LookupMember(ctx context.Context, roots []BindingTarget, name string, eligible func(Ref) bool, limit int) ([]MethodTarget, error) {
	type visit struct {
		owner     BindingTarget
		inherited bool
	}
	queue := make([]visit, 0, len(roots))
	for _, root := range roots {
		queue = append(queue, visit{owner: root})
	}
	// A longer alias path can reach a symbol directly after a shorter
	// inherited path. Keep both until the member evidence is combined.
	type route struct {
		symbol    SymbolID
		inherited bool
	}
	seen := map[route]Confidence{}
	targets := map[Ref]int{}
	var out []MethodTarget
	for head := 0; head < len(queue); head++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item := queue[head]
		symbol := h.index.SymbolOf(item.owner.Ref)
		key := route{symbol.ID, item.inherited}
		if prior, ok := seen[key]; ok && prior.AtLeast(item.owner.Confidence) {
			continue
		}
		seen[key] = item.owner.Confidence

		found := false
		// A direct member in any contributing declaration shadows the bases
		// of the entire symbol, including bases declared in a different part.
		for _, part := range symbol.Declarations {
			for _, target := range h.index.Namespace(part).Members(name) {
				if !target.IsDeclaration() || h.index.IsOverloadSignature(target) || !eligible(target) {
					continue
				}
				found = true
				if i, ok := targets[target]; ok {
					out[i].Inherited = out[i].Inherited && item.inherited
					out[i].Confidence = out[i].Confidence.Stronger(item.owner.Confidence)
					continue
				}
				if len(out) >= limit {
					return nil, ErrEdgeLimit
				}
				targets[target] = len(out)
				out = append(out, MethodTarget{BindingTarget: BindingTarget{Ref: target, Confidence: item.owner.Confidence}, Inherited: item.inherited})
			}
		}
		if found {
			continue
		}

		for _, part := range symbol.Declarations {
			// +spec=Aliases preserve the receiver's depth. Only an extends
			// clause can turn a direct member into an inherited member.
			// +link=component://docs/compiler/analysis.md#直接类型别名
			if alias, ok := h.index.DirectTypeAlias(part); ok {
				alias.Confidence = alias.Confidence.Weaker(item.owner.Confidence)
				queue = append(queue, visit{alias, item.inherited})
			}
			for _, e := range h.Clauses(part) {
				if e.RelationKind != pkg.Extends {
					continue
				}
				base := BindingTarget{Ref: e.Target, Confidence: e.Confidence}
				base.Confidence = base.Confidence.Weaker(item.owner.Confidence)
				queue = append(queue, visit{base, true})
			}
		}
	}
	return out, nil
}

// +spec=Generic arguments require one path to the declaring base. A
// shared member identity does not make two applications interchangeable.
// +link=component://docs/compiler/analysis.md#泛型实例化
func (h *TypeHierarchy) BasePath(ctx context.Context, root, base Ref, charge func(int) error) ([]Edge, error) {
	// Track predecessors instead of enumerating paths through a diamond.
	// A second incoming clause invalidates that step and every path using it.
	start, ok := h.nodes[root]
	if !ok {
		return nil, ctx.Err()
	}
	parents := map[int]int{}
	queue := []int{start}
	for head := 0; head < len(queue); head++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for step := range h.graph.Outgoing(queue[head]) {
			if h.index.Edges[step.EdgeID].RelationKind != pkg.Extends {
				continue
			}
			if err := charge(1); err != nil {
				return nil, err
			}
			if step.To == start {
				return nil, nil
			}
			if _, seen := parents[step.To]; seen {
				parents[step.To] = -1
				continue
			}
			parents[step.To] = step.EdgeID
			queue = append(queue, step.To)
		}
	}
	// Reuse the finished queue to size the result before copying any edges.
	if base == root {
		return nil, nil
	}
	ids := queue[:0]
	for base != root {
		node, ok := h.nodes[base]
		if !ok {
			return nil, nil
		}
		id, ok := parents[node]
		if !ok || id < 0 {
			return nil, nil
		}
		ids = append(ids, id)
		base = h.index.Edges[id].Source
	}
	path := make([]Edge, len(ids))
	for i, id := range ids {
		path[i] = h.index.Edges[id]
	}
	return path, nil
}

// Propagate an external instance model only along a unique chain of
// extends clauses. A local member lookup still runs before the model.
// +link=component://docs/frontend/typescript.md#声明环境
func (h *TypeHierarchy) inheritDeclarations(ctx context.Context, bases map[Ref]string) error {
	// Only this pass needs the reverse index. Borrow the outgoing rows.
	graph := h.graph
	if err := graph.Analyze(ctx); err != nil {
		return err
	}
	defer graph.Release()
	// Count extends clauses, including parallel sites, but ignore implements.
	counts := make([]int, graph.nodes)
	for _, step := range graph.edges {
		if err := ctx.Err(); err != nil {
			return err
		}
		if h.index.Edges[step.EdgeID].RelationKind == pkg.Extends {
			counts[step.From]++
		}
	}
	queue := make([]int, 0, len(bases))
	for base := range bases {
		if node, ok := h.nodes[base]; ok && base.IsDeclaration() {
			queue = append(queue, node)
		}
	}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		for step := range graph.Incoming(queue[i]) {
			if err := ctx.Err(); err != nil {
				return err
			}
			edge := &h.index.Edges[step.EdgeID]
			if edge.RelationKind != pkg.Extends || counts[step.From] != 1 {
				continue
			}
			if _, seen := bases[edge.Source]; !seen {
				bases[edge.Source] = bases[edge.Target]
				queue = append(queue, step.From)
			}
		}
	}
	return nil
}
