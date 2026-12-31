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

func (c Call) validCalleeReference(refs []Reference) bool {
	if c.CalleeReference == 0 {
		return true
	}
	if c.CalleeReference < 0 || c.CalleeReference > len(refs) || c.CalleeExpression.End != 0 {
		return false
	}
	ref := refs[c.CalleeReference-1]
	return ref.UseKind() == CallTargetUse && ref.Span == c.NameSpan
}

func (c Call) hasNamedReceiver() bool {
	return c.Receiver != "" && !c.ComputedReceiver && c.CalleeExpression.End == 0
}

// ReceiverSpan locates the immediate operand of a named member call.
// Computed accesses cannot establish a namespace qualifier.
func (f *Facts) ReceiverSpan(c Call) (Span, bool) {
	if !c.hasNamedReceiver() {
		return Span{}, false
	}
	at, ok := f.MemberReceivers[c.NameSpan]
	return at, ok
}

// IsReceiverName identifies a bare value read that may qualify a member.
func (r Reference) IsReceiverName() bool {
	return !r.Member && r.Receiver == "" && r.Space() == ValueSpace &&
		(r.UseKind() == NameUse || r.Kind == pkg.Reads)
}

func (c Call) validReceiverReference(f *Facts) bool {
	if c.ReceiverReference == 0 {
		return true
	}
	if c.ReceiverReference < 0 || c.ReceiverReference > len(f.References) || !c.hasNamedReceiver() {
		return false
	}
	r := f.References[c.ReceiverReference-1]
	// Checkpoints retain the ordinal and token ranges, omitting the syntax map.
	if f.MemberReceivers != nil && f.MemberReceivers[c.NameSpan] != r.Span {
		return false
	}
	return r.IsReceiverName() && r.Name == c.Receiver && c.Start <= r.Start && r.Start < r.End && r.End <= c.NameSpan.Start
}

// CallClassification records conversions without a bindable callee token.
type CallClassification struct {
	Conversions map[SourceLocation]bool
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
	Direct           *Ref // Borrowed from the callee reference when included, otherwise resolved at the call.
	Qualifier        *Ref // Namespace import borrowed from the receiver when included.
	Targets          []UseBinding
	Origin           pkg.TargetOrigin // Checked or inferred outside origin. Repository targets take priority.
	Unbound          UnboundCallee
	dispatchComplete bool
	Excluded         bool // External admission is independent of a selected member’s fallback origin.
}

// CalleeBinding follows the frontend link, including before classification.
// Only retain the returned pointer once all binding passes have finished.
func (g *Graph) CalleeBinding(path string, call Call) *ReferenceBinding {
	inputs := g.Discovery[path]
	if call.CalleeReference == 0 || inputs == nil {
		return nil
	}
	return g.BindingFor(inputs.References[call.CalleeReference-1])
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
