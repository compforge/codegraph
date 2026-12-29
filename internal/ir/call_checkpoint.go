package ir

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/pkg"
)

// resolutionRecord contains operands that may cross document boundaries.
// +spec=Only explicit hierarchy clauses participate in lookup. Contract
// edges added later by binding are not bases, even if they also say implements.
// +link=component://docs/ir/README.md#恢复依赖分析
type resolutionRecord struct {
	CallInputs
	Clauses                      map[Ref][]int
	Names                        map[SourceLocation]NameBinding
	Callables                    map[SourceLocation]CallableBinding
	Proofs, TypeSteps, FlowSteps int
}

func (g *Graph) resolutionRecord() resolutionRecord {
	r := resolutionRecord{
		CallInputs: g.Resolution.Inputs, Names: g.Resolution.Names, Callables: g.Resolution.Callables,
		Proofs: g.proofs, TypeSteps: g.Values.Steps, FlowSteps: g.FlowSteps,
	}
	if g.Resolution.Hierarchy != nil {
		r.Clauses = g.Resolution.Hierarchy.clauses
	}
	return r
}

func (r *resolutionRecord) restore(ctx context.Context, g *Graph) error {
	x := g.Index
	l := x.limits
	if r.Proofs < 0 || r.Proofs > l.Evidence || r.TypeSteps < 0 || r.TypeSteps > l.TypeSteps || r.FlowSteps < 0 || r.FlowSteps > l.FlowSteps {
		return fmt.Errorf("invalid checkpoint work counts")
	}
	if err := r.CallInputs.VerifyPlans(x.Files); err != nil {
		return err
	}
	for owner, ids := range r.Clauses {
		for i, id := range ids {
			if id < 0 || id >= len(x.Edges) || i > 0 && ids[i-1] >= id {
				return fmt.Errorf("invalid hierarchy edge %d", id)
			}
			e := x.Edges[id]
			if e.Source != owner || e.Kind != pkg.Extends && e.Kind != pkg.Implements {
				return fmt.Errorf("invalid hierarchy clause %d", id)
			}
		}
	}
	g.Resolution = CallResolution{
		documents:         x.documentIndex,
		Inputs:            r.CallInputs,
		Hierarchy:         &TypeHierarchy{index: x, clauses: r.Clauses},
		Names:             r.Names,
		Callables:         r.Callables,
		FunctionSummaries: make(map[string]map[Span]FunctionSummary),
	}
	if err := g.verifyNames(ctx); err != nil {
		return err
	}
	g.Values = NewValueGraph(l.TypeSteps)
	g.proofs, g.Values.Steps, g.FlowSteps = r.Proofs, r.TypeSteps, r.FlowSteps
	g.Selections = make(map[SourceLocation]Selection)
	x.Reaching = make(map[string]ReachingDefinitions)
	return nil
}

func (x *Index) validOperands(targets []BindingTarget) bool {
	for _, t := range targets {
		if _, ok := x.Entities[t.Ref]; !ok || !t.Confidence.Valid() {
			return false
		}
	}
	return true
}

// Preserve a known empty selection, member alternatives and receiver identity.
// The type inference graph and instantiated receiver types end at preparation.
type selectionRecord struct {
	Known, ProjectedOperand, ExternalProperty bool
	Receiver                                  SymbolID
	Members                                   []MethodTarget
	Property                                  *PropertySite
	Kind                                      CompositionKind
	Parts                                     []selectionRecord
}

func selectedOperands(s Selection) selectionRecord {
	r := selectionRecord{Known: s.Known, ProjectedOperand: s.ProjectedOperand, ExternalProperty: s.ExternalProperty,
		Receiver: s.Receiver.Symbol, Members: s.Members, Property: s.Property, Kind: s.PartsKind()}
	for _, part := range s.Parts {
		r.Parts = append(r.Parts, selectedOperands(part))
	}
	return r
}

func (r selectionRecord) restore(x *Index) (Selection, error) {
	s := Selection{Known: r.Known, ProjectedOperand: r.ProjectedOperand, ExternalProperty: r.ExternalProperty,
		Members: r.Members, Property: r.Property, Receiver: Type{Symbol: r.Receiver}}
	if r.Kind == Intersection {
		s.Receiver.Compound = &Composition[Type]{Kind: Intersection}
	} else if r.Kind != Union {
		return Selection{}, fmt.Errorf("invalid selection operator %d", r.Kind)
	}
	if err := x.verifySelection(s); err != nil {
		return Selection{}, err
	}
	for _, part := range r.Parts {
		v, err := part.restore(x)
		if err != nil {
			return Selection{}, err
		}
		s.Parts = append(s.Parts, v)
	}
	return s, nil
}
