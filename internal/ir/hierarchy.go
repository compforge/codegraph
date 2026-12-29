package ir

import (
	"context"
	"iter"

	"github.com/compforge/codegraph/pkg"
)

// ContractEdge anchors the relation at the implementing name and its proof at the contract.
func (x *Index) ContractEdge(source, target Ref, kind pkg.RelationKind, basis string, confidence Confidence) Edge {
	return Edge{Source: source, Target: target, Kind: kind, Basis: basis, Confidence: confidence,
		Path: source.Path, Span: x.Files[source.Path].Declarations[source.Declaration].NameSpan,
		Evidence: []Evidence{{Basis: basis, Confidence: confidence, Location: x.Entities[target].NameLocation}}}
}

// TypeHierarchy indexes only explicit type clauses. Later method contracts
// can also produce implements edges, but never become bases for lookup.
// +link=component://docs/compiler/README.md
type TypeHierarchy struct {
	index   *Index
	clauses map[Ref][]int
}

func (g *Graph) IndexHierarchy(ctx context.Context) error {
	h := &TypeHierarchy{index: g.Index, clauses: map[Ref][]int{}}
	for i, e := range g.Index.Edges {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.Kind == pkg.Extends || e.Kind == pkg.Implements {
			h.clauses[e.Source] = append(h.clauses[e.Source], i)
		}
	}
	if len(g.Preparation.DeclarationBases) > 0 {
		if err := h.inheritDeclarations(ctx, g.Preparation.DeclarationBases); err != nil {
			return err
		}
	}
	g.Resolution.Hierarchy = h
	return nil
}

func (h *TypeHierarchy) Clauses(owner Ref) iter.Seq2[int, Edge] {
	return func(yield func(int, Edge) bool) {
		for _, id := range h.clauses[owner] {
			if !yield(id, h.index.Edges[id]) {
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

// LookupMember follows bound bases, stopping at a matching declaration on each branch.
func (h *TypeHierarchy) LookupMember(ctx context.Context, roots []BindingTarget, name string, eligible func(Ref) bool, limit int) ([]MethodTarget, error) {
	type visit struct {
		owner     BindingTarget
		inherited bool
	}
	queue := make([]visit, 0, len(roots))
	for _, root := range roots {
		queue = append(queue, visit{owner: root})
	}
	seen := map[SymbolID]Confidence{}
	targets := map[Ref]int{}
	var out []MethodTarget
	for head := 0; head < len(queue); head++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item := queue[head]
		symbol := h.index.SymbolOf(item.owner.Ref)
		if prior, ok := seen[symbol.ID]; ok && prior.AtLeast(item.owner.Confidence) {
			continue
		}
		seen[symbol.ID] = item.owner.Confidence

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
			for _, e := range h.Clauses(part) {
				if e.Kind != pkg.Extends {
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
	parents := map[Ref]int{}
	queue := []Ref{root}
	for head := 0; head < len(queue); head++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for id, e := range h.Clauses(queue[head]) {
			if e.Kind != pkg.Extends {
				continue
			}
			if err := charge(1); err != nil {
				return nil, err
			}
			if e.Target == root {
				return nil, nil
			}
			if _, seen := parents[e.Target]; seen {
				parents[e.Target] = -1
				continue
			}
			parents[e.Target] = id
			queue = append(queue, e.Target)
		}
	}
	var path []Edge
	for base != root {
		id, ok := parents[base]
		if !ok || id < 0 {
			return nil, nil
		}
		e := h.index.Edges[id]
		path = append(path, e)
		base = e.Source
	}
	return path, nil
}

// Propagate an external instance model only along a unique chain of
// extends clauses. A local member lookup still runs before the model.
// +link=component://docs/frontend/typescript.md#声明环境
func (h *TypeHierarchy) inheritDeclarations(ctx context.Context, bases map[Ref]string) error {
	children := map[Ref][]Ref{}
	for child := range h.clauses {
		if err := ctx.Err(); err != nil {
			return err
		}
		var parent Ref
		for _, e := range h.Clauses(child) {
			if e.Kind != pkg.Extends {
				continue
			}
			if parent.IsDeclaration() {
				parent = Ref{}
				break
			}
			parent = e.Target
		}
		if parent.IsDeclaration() {
			children[parent] = append(children[parent], child)
		}
	}
	queue := make([]Ref, 0, len(bases))
	for base := range bases {
		queue = append(queue, base)
	}
	for i := 0; i < len(queue); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		parent := queue[i]
		for _, child := range children[parent] {
			if _, seen := bases[child]; !seen {
				bases[child] = bases[parent]
				queue = append(queue, child)
			}
		}
	}
	return nil
}
