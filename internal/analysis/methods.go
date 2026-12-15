package analysis

import (
	"context"

	"github.com/compforge/codegraph/pkg"
)

// ContractEdge anchors the relation at the implementing name and its proof at the contract.
func (x *Index) ContractEdge(source, target Ref, kind pkg.RelationKind, basis string, confidence Confidence) Edge {
	return Edge{Source: source, Target: target, Kind: kind, Basis: basis, Confidence: confidence,
		Path: source.Path, Span: x.Files[source.Path].Declarations[source.Declaration].NameSpan,
		Evidence: []Evidence{{Basis: basis, Confidence: confidence, Location: x.Entities[target].NameLocation}}}
}

type MethodIndex struct {
	index *Index
	Bases map[Ref][]BindingTarget
}

func NewMethodIndex(index *Index) *MethodIndex {
	m := &MethodIndex{index: index, Bases: map[Ref][]BindingTarget{}}
	for _, e := range index.Edges {
		if e.Kind == "extends" {
			m.Bases[e.Source] = append(m.Bases[e.Source], BindingTarget{Ref: e.Target, Confidence: e.Confidence})
		}
	}
	return m
}

type MethodTarget struct {
	BindingTarget
	Inherited bool
}

// +why=`Direct methods stop lookup on that inheritance branch; multiple base branches remain candidates without runtime MRO proof`
func (index *MethodIndex) Lookup(ctx context.Context, roots []BindingTarget, name string, eligible func(Ref) bool, limit int) ([]MethodTarget, error) {
	return index.LookupMember(ctx, roots, name, func(r Ref) bool {
		return index.index.Files[r.Path].Declarations[r.Declaration].Kind == "method" && eligible(r)
	}, limit)
}

// LookupMember follows bound bases, stopping at a matching declaration on each branch.
func (index *MethodIndex) LookupMember(ctx context.Context, roots []BindingTarget, name string, eligible func(Ref) bool, limit int) ([]MethodTarget, error) {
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
		symbol := index.index.SymbolOf(item.owner.Ref)
		if prior, ok := seen[symbol.ID]; ok && prior.AtLeast(item.owner.Confidence) {
			continue
		}
		seen[symbol.ID] = item.owner.Confidence

		found := false
		// A direct member in any contributing declaration shadows the bases
		// of the entire symbol, including bases declared in a different part.
		for _, part := range symbol.Declarations {
			for _, target := range index.index.Namespace(part).Members(name) {
				if !target.IsDeclaration() || !eligible(target) {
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
			for _, base := range index.Bases[part] {
				base.Confidence = base.Confidence.Weaker(item.owner.Confidence)
				queue = append(queue, visit{base, true})
			}
		}
	}
	return out, nil
}
