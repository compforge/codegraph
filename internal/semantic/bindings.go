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
	if len(out) > 1 {
		for i := range out {
			out[i].Confidence = out[i].Confidence.Weaker(Constrained)
		}
	}
	return out
}

// ReferenceBinding identifies an occurrence by document and ordinal. A
// failed proof retains the occurrence and reason without inventing a target.
type ReferenceBinding struct {
	Path          string
	Reference     int
	Operation     pkg.RelationKind
	Targets       []BindingTarget
	Members       []MethodTarget // Preserve inherited lookup evidence for dispatch.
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
