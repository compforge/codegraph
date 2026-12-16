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

// NameBinding links a value operand to its lexical definition or the
// declarations visible through a value import. A local can lack a public Ref.
type NameBinding struct {
	Local   Span
	Targets []BindingTarget
}

// BindName charges each retained operand once, including ambiguous targets.
func (g *Graph) BindName(at SourceLocation, b NameBinding, limit int) error {
	if _, exists := g.Names[at]; exists {
		return nil
	}
	if len(b.Targets) > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	g.Names[at] = b
	g.proofs += len(b.Targets)
	return nil
}

// Selection records lookup before filtering by read, write or invocation.
// +spec=A known receiver with no legal member blocks speculative name fallback.
// +link=component://docs/compiler.md
type Selection struct {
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

func (b CallableBinding) Proofs() []TargetProof {
	if len(b.Targets) == 0 {
		return nil
	}
	proofs := make([]TargetProof, 0, len(b.Targets))
	for _, t := range b.Targets {
		proofs = append(proofs, TargetProof{Target: t.Ref, Confidence: t.Confidence, Basis: b.Basis})
	}
	return proofs
}
