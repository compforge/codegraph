package semantic

import "github.com/compforge/codegraph/pkg"

func UniqueBindingTargets(targets []BindingTarget) []BindingTarget {
	out := make([]BindingTarget, 0, len(targets))
	indexes := map[Ref]int{}
	for _, target := range targets {
		if i, ok := indexes[target.Ref]; ok {
			// Duplicate routes are independent proofs of the same binding.
			out[i].Confidence = out[i].Confidence.Stronger(target.Confidence)
		} else {
			indexes[target.Ref] = len(out)
			out = append(out, target)
		}
	}
	return constrainAmbiguous(out)
}

func constrainAmbiguous(out []BindingTarget) []BindingTarget {
	if len(out) > 1 {
		for i := range out {
			out[i].Confidence = out[i].Confidence.Weaker(Constrained)
		}
	}
	return out
}

// NameBinding preserves navigation targets independently of the value
// source. ValueSite may name a private local or a stable exported binding.
type NameBinding struct {
	ValueSite SourceLocation
	Targets   []BindingTarget
}

// BindName charges each retained operand once, including ambiguous targets.
func (g *Graph) BindName(at SourceLocation, b NameBinding, limit int) error {
	if _, exists := g.Names[at]; exists {
		return nil
	}
	if len(b.Targets) > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	if len(b.Targets) == 1 && b.Targets[0].IsDeclaration() {
		target := b.Targets[0]
		d := g.Scope.Files[target.Path].Declarations[target.Declaration]
		if d.ImmutableBinding {
			b.ValueSite = SourceLocation{Path: target.Path, Span: d.NameSpan}
		}
	}
	g.Names[at] = b
	g.proofs += len(b.Targets)
	return nil
}

// Selection records lookup before filtering by read, write or invocation.
// +spec=A known receiver with no legal member blocks speculative name fallback.
// +link=component://docs/compiler.md
type Selection struct {
	// Parts mirror a compound receiver until the language checks the requested operation.
	Parts    []Selection
	Receiver Type
	Members  []MethodTarget
	Known    bool
}

// DeferSelector leaves a reference for type-directed lookup. Qualified
// imports have already been handled by name binding.
func (g *Graph) DeferSelector(path string, ordinal int) {
	g.MemberUses[path] = append(g.MemberUses[path], ordinal)
}

// ReferenceBinding identifies an occurrence by document and ordinal. A
// failed proof retains the occurrence and reason without inventing a target.
type ReferenceBinding struct {
	Path          string
	Reference     int
	Operation     pkg.RelationKind
	Targets       []BindingTarget
	Basis, Reason string
	State         MatchState
}

func (out *Graph) Remaining(limit int) int { return limit - out.proofs }

func (out *Graph) Bind(f Facts, ordinal int, b ReferenceBinding, limit int) error {
	if len(b.Targets) > out.Remaining(limit) {
		return ErrEdgeLimit
	}
	b.Path, b.Reference = f.Path, ordinal
	r := f.References[ordinal]
	if b.Operation == "" {
		b.Operation = r.UseKind()
	}
	if r.UseKind() == CallTargetUse {
		if out.callees == nil {
			out.callees = map[SourceLocation]int{}
		}
		out.callees[SourceLocation{Path: f.Path, Span: r.Span}] = len(out.Bindings)
	}
	b.State = TargetState(b.Targets)
	if b.State != Unresolved {
		b.Reason = ""
	}
	out.Bindings = append(out.Bindings, b)
	out.proofs += len(b.Targets)
	return nil
}

// CallableBinding identifies the function values available at a callee token.
// +spec=The lexical binding survives even when an alias invokes another declaration.
// +link=component://docs/compiler.md
type CallableBinding struct {
	Targets []BindingTarget
	Basis   string
}

func (g *Graph) BindCallable(at SourceLocation, b CallableBinding, limit int) error {
	if len(b.Targets) == 0 {
		return nil
	}
	if _, exists := g.Callables[at]; exists {
		return nil
	}
	if len(b.Targets) > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	g.Callables[at] = b
	g.proofs += len(b.Targets)
	return nil
}

func (b CallableBinding) Proofs() []UseBinding {
	if len(b.Targets) == 0 {
		return nil
	}
	proofs := make([]UseBinding, 0, len(b.Targets))
	for _, t := range b.Targets {
		proofs = append(proofs, UseBinding{Target: t.Ref, Confidence: t.Confidence, Basis: b.Basis})
	}
	return proofs
}

// +spec=Every constituent lookup consumes the same type budget as a plain receiver.
// A failed lookup cannot publish a partial set of branches.
// +link=component://docs/analysis.md#固定点求解
func (r Inference) lookup(t Type, name string) (Selection, error) {
	s := Selection{Receiver: t, Known: true}
	if t.Compound == nil {
		members, err := r.Member(t, name)
		if err != nil {
			return Selection{}, err
		}
		s.Members = members
		return s, r.Values.Charge(len(members))
	}
	if len(t.Layers) != 0 || !t.AllowsMember(name) {
		return s, nil
	}
	if err := r.Values.Charge(len(t.Compound.Parts)); err != nil {
		return Selection{}, err
	}
	for _, part := range t.Compound.Parts {
		part.Confidence = part.Confidence.Weaker(t.Confidence)
		child, err := r.lookup(part, name)
		if err != nil {
			return Selection{}, err
		}
		s.Parts = append(s.Parts, child)
	}
	return s, nil
}
