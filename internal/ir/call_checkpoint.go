package ir

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/pkg"
)

// resolutionRecord contains operands that may cross document boundaries.
// +spec=Only explicit hierarchy clauses participate in lookup. Contract
// edges added later by binding are not bases, even if they also say implements.
// +link=component://docs/ir.md#恢复依赖分析
type resolutionRecord struct {
	Plans                        []CallPlan
	Clauses                      map[Ref][]int
	Names                        map[SourceLocation]NameBinding
	Callables                    map[SourceLocation]CallableBinding
	GoCalls                      GoCallInputs
	ModuleCalls                  ModuleCallInputs
	Proofs, TypeSteps, FlowSteps int
}

func (g *Graph) resolutionRecord() resolutionRecord {
	r := resolutionRecord{
		Plans: g.CallPlans, Names: g.Names, Callables: g.Callables,
		GoCalls: g.GoCalls, ModuleCalls: g.ModuleCalls,
		Proofs: g.proofs, TypeSteps: g.Values.Steps, FlowSteps: g.FlowSteps,
	}
	if g.Hierarchy != nil {
		r.Clauses = g.Hierarchy.clauses
	}
	return r
}

func (r *resolutionRecord) restore(ctx context.Context, g *Graph) error {
	x := g.Index
	l := x.limits
	if r.Proofs < 0 || r.Proofs > l.Evidence || r.TypeSteps < 0 || r.TypeSteps > l.TypeSteps || r.FlowSteps < 0 || r.FlowSteps > l.FlowSteps {
		return fmt.Errorf("invalid checkpoint work counts")
	}
	seen := make(map[string]bool, len(x.Files))
	for i, p := range r.Plans {
		if len(p.Paths) == 0 || p.Strategy > ECMACalls || i > 0 && r.Plans[i-1].Name >= p.Name {
			return fmt.Errorf("invalid call plan %q", p.Name)
		}
		for j, path := range p.Paths {
			if _, ok := x.Files[path]; !ok || seen[path] || j > 0 && p.Paths[j-1] >= path {
				return fmt.Errorf("invalid document %q in call plan %q", path, p.Name)
			}
			seen[path] = true
		}
	}
	if len(seen) != len(x.Files) {
		return fmt.Errorf("incomplete call plans")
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
	for site, b := range r.Names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !x.validLocation(&site) || b.ValueSite != (SourceLocation{}) && !x.validLocation(&b.ValueSite) || !x.validOperands(b.Targets) {
			return fmt.Errorf("invalid name operand at %v", site)
		}
	}
	for site, b := range r.Callables {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !x.validLocation(&site) || len(b.Targets) == 0 || !x.validOperands(b.Targets) {
			return fmt.Errorf("invalid callable operand at %v", site)
		}
	}
	g.Hierarchy = &TypeHierarchy{index: x, clauses: r.Clauses}
	g.CallPlans, g.GoCalls, g.ModuleCalls = r.Plans, r.GoCalls, r.ModuleCalls
	g.Names, g.Callables = r.Names, r.Callables
	g.Values = NewValueGraph(l.TypeSteps)
	g.proofs, g.Values.Steps, g.FlowSteps = r.Proofs, r.TypeSteps, r.FlowSteps
	g.Selections = make(map[SourceLocation]Selection)
	g.Flow = make(map[string]ControlFlow)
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
	if a := r.Receiver.Anchor; a != (Ref{}) && !x.validRef(a) {
		return Selection{}, fmt.Errorf("invalid receiver %v", a)
	}
	if r.Kind == Intersection {
		s.Receiver.Compound = &Composition[Type]{Kind: Intersection}
	} else if r.Kind != Union {
		return Selection{}, fmt.Errorf("invalid selection operator %d", r.Kind)
	}
	if p := s.Property; p != nil && (!x.validLocation(&p.SourceLocation) || !inSource(p.Key, x.Files[p.Path].Source)) {
		return Selection{}, fmt.Errorf("invalid property %v", p)
	}
	for _, m := range s.Members {
		if _, ok := x.Entities[m.Ref]; !ok || !m.IsDeclaration() || !m.Confidence.Valid() {
			return Selection{}, fmt.Errorf("invalid member %v", m.Ref)
		}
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

// Detach the two syntax extensions on a shallow copy. Other value tables
// contain source identities and scalars, and can be streamed as they stand.
func checkpointValues(v *ValueFlow) *ValueFlow {
	if v == nil {
		return nil
	}
	out := *v
	out.Syntax = nil
	if v.Literals != nil {
		out.Literals = make(map[Span]ObjectLiteral, len(v.Literals))
		for at, literal := range v.Literals {
			out.Literals[at] = ObjectLiteral{Fields: literal.Fields}
		}
	}
	return &out
}
