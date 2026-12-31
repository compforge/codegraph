package ir

import (
	"context"
	"fmt"
	"iter"

	"github.com/compforge/codegraph/pkg"
)

// ContractEdge anchors the relation at the implementing name and its proof at the contract.
func (x *Result) ContractEdge(source, target Ref, kind pkg.RelationKind, basis string, confidence Confidence) EdgeProof {
	return EdgeProof{
		Key:      EdgeKey{Source: source, Target: target, Kind: kind, Path: source.Path, Span: x.Files[source.Path].Declarations[source.Declaration].NameSpan},
		Evidence: Evidence{Basis: basis, Confidence: confidence, Location: x.Nodes[target].NameLocation},
	}
}

// HeritageEdge identifies the same source clause during binding, lookup and finalization.
func (site UseSite) HeritageEdge(path string, span Span, target Ref) EdgeKey {
	return EdgeKey{Source: SourceRef(path, site.Owner), Target: target, Kind: site.Form, Path: path, Span: span}
}

// TypeHierarchy selects bound source clauses from the shared topology.
// +spec=Only a bound source clause can introduce a base. Method contracts
// added later can have the same relation kind, including after resume.
// +link=component://docs/ir/README.md#恢复依赖分析
type TypeHierarchy struct {
	topology Topology
	clauses  []bool
}

func (g *Graph) typeHierarchy(ctx context.Context) (*TypeHierarchy, error) {
	h := &TypeHierarchy{topology: g.Topology()}
	next := 0
	for path, uses := range g.Uses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		f := g.Files[path]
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
				edge := u.HeritageEdge(path, f.TypeRelations[u.Ordinal].Span, b.Target)
				if next >= len(g.Edges) || g.Edges[next].Key() != edge {
					id, ok := g.EdgeID(edge)
					if !ok {
						return nil, fmt.Errorf("%s: missing edge for type clause %d", path, u.Ordinal)
					}
					next = id
				}
				if h.clauses == nil {
					h.clauses = make([]bool, len(g.Edges))
				}
				h.clauses[next] = true
				next++
			}
		}
	}
	if h.clauses != nil {
		if err := h.topology.prepare(ctx, false); err != nil {
			return nil, err
		}
	}
	return h, ctx.Err()
}

func (h *TypeHierarchy) clause(id int) bool {
	return id < len(h.clauses) && h.clauses[id]
}

func (h *TypeHierarchy) extends(id int) bool {
	return h.clause(id) && h.topology.result.Edges[id].RelationKind == pkg.Extends
}

func (g *Graph) IndexHierarchy(ctx context.Context) error {
	h, err := g.typeHierarchy(ctx)
	if err != nil {
		return err
	}
	if h.clauses != nil && len(g.Preparation.DeclarationBases) > 0 {
		if err := h.inheritDeclarations(ctx, g.Preparation.DeclarationBases); err != nil {
			return err
		}
	}
	g.Resolution.Hierarchy = h
	return nil
}

func (h *TypeHierarchy) Clauses(owner Ref) iter.Seq2[int, Edge] {
	return func(yield func(int, Edge) bool) {
		if h.clauses == nil {
			return
		}
		for id := range h.topology.Outgoing(owner) {
			if h.clause(id) && !yield(id, h.topology.result.Edges[id]) {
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
		return h.topology.result.Files[r.Path].Declarations[r.Declaration].Kind == "method" && eligible(r)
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
		symbol := h.topology.result.SymbolOf(item.owner.Ref)
		key := route{symbol.ID, item.inherited}
		if prior, ok := seen[key]; ok && prior.AtLeast(item.owner.Confidence) {
			continue
		}
		seen[key] = item.owner.Confidence

		found := false
		// A direct member in any contributing declaration shadows the bases
		// of the entire symbol, including bases declared in a different part.
		for _, part := range symbol.Declarations {
			for _, target := range h.topology.index.Namespace(part).Members(name) {
				if !target.IsDeclaration() || h.topology.result.IsOverloadSignature(target) || !eligible(target) {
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
			if alias, ok := h.topology.result.DirectTypeAlias(part); ok {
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
	if h.clauses == nil {
		return nil, ctx.Err()
	}
	t := h.topology
	if err := t.prepare(ctx, false); err != nil {
		return nil, err
	}
	x := t.index.topology
	start, ok := x.nodes[root]
	if !ok {
		return nil, nil
	}
	parents := map[int]int{}
	queue := []int{start}
	for head := 0; head < len(queue); head++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for id, next := range x.out.edges(queue[head]) {
			if !h.extends(id) {
				continue
			}
			if err := charge(1); err != nil {
				return nil, err
			}
			if next == start {
				return nil, nil
			}
			if _, seen := parents[next]; seen {
				parents[next] = -1
				continue
			}
			parents[next] = id
			queue = append(queue, next)
		}
	}
	// Reuse the finished queue to collect the path in base-to-receiver order.
	if base == root {
		return nil, nil
	}
	ids := queue[:0]
	for base != root {
		node, ok := x.nodes[base]
		if !ok {
			return nil, nil
		}
		id, ok := parents[node]
		if !ok || id < 0 {
			return nil, nil
		}
		ids = append(ids, id)
		base = t.result.Edges[id].Source
	}
	path := make([]Edge, len(ids))
	for i, id := range ids {
		path[i] = t.result.Edges[id]
	}
	return path, nil
}

// Propagate an external instance model only along a unique chain of
// extends clauses. A local member lookup still runs before the model.
// +link=component://docs/frontend/typescript.md#声明环境
func (h *TypeHierarchy) inheritDeclarations(ctx context.Context, bases map[Ref]string) error {
	t := h.topology
	x := t.index.topology
	in, err := x.reverse(ctx, t.result.Edges)
	if err != nil {
		return err
	}
	// A second extends clause blocks propagation even for parallel edges.
	counts := make([]int, len(x.nodes))
	for id := range h.clauses {
		if err := ctx.Err(); err != nil {
			return err
		}
		if h.extends(id) {
			counts[in.links[id].peer]++
		}
	}
	queue := make([]int, 0, len(bases))
	for base := range bases {
		if n, ok := x.nodes[base]; ok && base.IsDeclaration() {
			queue = append(queue, n)
		}
	}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		for id, child := range in.edges(queue[i]) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !h.extends(id) || counts[child] != 1 {
				continue
			}
			edge := &t.result.Edges[id]
			if _, seen := bases[edge.Source]; !seen {
				bases[edge.Source] = bases[edge.Target]
				queue = append(queue, child)
			}
		}
	}
	return nil
}
