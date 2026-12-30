package ir

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// CalleeSpan keeps a computed call distinct from calls inside its operand.
func (c Call) CalleeSpan() Span {
	if c.CalleeExpression.End != 0 {
		return c.CalleeExpression
	}
	return c.NameSpan
}

// CallClassification connects application syntax to lexical bindings.
// CallSite.Callee borrows the binding directly once classification finishes.
// +link=component://docs/ir/README.md#事实的生命周期
type CallClassification struct {
	callees     map[SourceLocation]int
	Conversions map[SourceLocation]bool // Type applications without a bindable callee token.
}

func (c *CallClassification) Release() { *c = CallClassification{} }

// A qualified import can name a module export or an instance member. Module
// binding resolves exports before inference. A deferred selector on an imported
// value can therefore use the same checked selection as a local receiver.
func (g *Graph) MemberCallee(path string, c Call) Selection {
	if len(c.Targets) > 0 {
		if c.Targets[0].Kind != "method" {
			return Selection{}
		}
	} else if !c.Imported || c.Receiver == "" {
		return Selection{}
	}
	return g.Selections[SourceLocation{Path: path, Span: c.CalleeSpan()}]
}

// CallSite records one application after semantic classification. The callee
// can bind to an interface while dispatch contributes additional targets.
type CallSite struct {
	graph.ElementState
	Ordinal, Owner   int
	Callee           *ReferenceBinding
	Targets          []UseBinding
	Origin           pkg.TargetOrigin // Checked or inferred outside origin. Repository targets take priority.
	Unbound          UnboundCallee
	dispatchComplete bool
	Excluded         bool // External admission is independent of a selected member’s fallback origin.
}

// CalleeAt exposes the name binding before applications are classified.
func (g *Graph) CalleeAt(path string, at Span) *ReferenceBinding {
	if i, ok := g.Classification.callees[SourceLocation{Path: path, Span: at}]; ok {
		return &g.Bindings[i]
	}
	return nil
}

func (g *Graph) CandidateCalls(f Facts) iter.Seq2[*CallSite, Call] {
	return func(yield func(*CallSite, Call) bool) {
		for i := range g.Calls[f.Path] {
			site := &g.Calls[f.Path][i]
			c := f.Calls[site.Ordinal]
			if !site.Excluded && !yield(site, c) {
				return
			}
		}
	}
}

// BindCallee fills a missing navigation target only when the selected
// property itself declares the callable body. Preserve lexical bindings.
func (g *Graph) BindCallee(site *CallSite, target BindingTarget, limit int) error {
	b := site.Callee
	if b == nil || b.State != Unresolved {
		return nil
	}
	if g.Remaining(limit) < 1 {
		return ErrEvidenceLimit
	}
	b.Targets = []BindingTarget{target}
	b.State, b.Basis, b.Reason = Bound, "callable_binding", ""
	g.proofs++
	return nil
}

func (g *Graph) BindCall(site *CallSite, limit int, proofs ...UseBinding) error {
	if len(proofs) > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	g.proofs += len(proofs)
	for _, proof := range proofs {
		proof.Roles = RoleCall
		site.Targets = append(site.Targets, proof)
	}
	g.EvaluateCall(site)
	return nil
}

// ArgumentBinding connects a positional argument to one declared parameter.
// Both contextual typing and dispatch can use it once the callee is known.
type ArgumentBinding struct {
	Site   SourceLocation
	Callee Ref
	Slot   int
}

func (g *Graph) BindArgument(param SourceLocation, b ArgumentBinding, limit int) error {
	if g.Remaining(limit) < 1 {
		return ErrEvidenceLimit
	}
	if g.Resolution.ParameterInputs == nil {
		g.Resolution.ParameterInputs = make(map[SourceLocation][]ArgumentBinding)
	}
	g.Resolution.ParameterInputs[param] = append(g.Resolution.ParameterInputs[param], b)
	g.proofs++
	return nil
}

// Operand returns no site when an omitted or spread argument obscures the slot.
func (b ArgumentBinding) Operand(g *Graph) SourceLocation {
	v := g.Scope.Files[b.Site.Path].Values
	if v == nil {
		return SourceLocation{}
	}
	args := v.Arguments[b.Site.Span]
	if b.Slot >= len(args) {
		return SourceLocation{}
	}
	owner := g.Scope.Files[b.Callee.Path]
	if owner.Values != nil && owner.Values.FixedArity {
		name := owner.Declarations[b.Callee.Declaration].NameSpan
		if len(args) != len(owner.Values.ParameterSites[name]) {
			return SourceLocation{}
		}
	}
	return SourceLocation{Path: b.Site.Path, Span: args[b.Slot]}
}

func Invokes(targets []UseBinding, target Ref) bool {
	for _, p := range targets {
		if p.Target == target {
			return true
		}
	}
	return false
}
