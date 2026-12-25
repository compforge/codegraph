package ir

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
)

// Internal operations share the relation kind type with public operations.
const (
	CompositeKeyUse pkg.RelationKind = "composite_key_use"
	TypeConversion  pkg.RelationKind = "type_conversion"
	NameUse         pkg.RelationKind = "name_use"
	CallTargetUse   pkg.RelationKind = "call_target_use"

	ReadWriteUse pkg.RelationKind = "read_write_use"
	// DecoratorBinding carries the owner's proof of the decorator value.
	// Only the occurrence can decorate the modified declaration.
	DecoratorBinding pkg.RelationKind = "decorator_binding"
)

// +spec=The use budget and language resolvers consume the same in-scope candidates.
// +link=component://docs/kinds.md
func (f Facts) CandidateCalls(yield func(Call) bool) {
	for _, c := range f.Calls {
		if (f.External == nil || !f.External.CallOrigin(c).OutsideRepository()) && !yield(c) {
			return
		}
	}
}

func (p AnalysisPlan) CandidateReferences(f Facts) iter.Seq2[int, Reference] {
	return func(yield func(int, Reference) bool) {
		for i, r := range f.References {
			target, state := f.Local(r)
			if !r.Candidate(state) || p.OmitReference(f, r, target, state) || f.External != nil && f.External.ReferenceOrigin(r, state != NotApplicable).OutsideRepository() {
				continue
			}
			if !yield(i, r) {
				return
			}
		}
	}
}

func (f Facts) TypeRelationOrigin(h TypeRelation) pkg.TargetOrigin {
	if f.External == nil {
		return pkg.OriginUnknown
	}
	return f.External.TypeRelationOrigin(h)
}

func (f Facts) CandidateTypes(yield func(TypeRelation) bool) {
	for _, h := range f.TypeRelations {
		if !f.TypeRelationOrigin(h).OutsideRepository() && !yield(h) {
			return
		}
	}
}

// Candidate excludes known shadow-only bindings. The
// original records remain available to call resolution and shadowing checks.
func (r Reference) Candidate(state MatchState) bool {
	return state != Shadowed || r.Kind == CompositeKeyUse || r.Kind == pkg.Decorates || r.Member || r.Receiver != ""
}

func (r Reference) UseKind() pkg.RelationKind {
	if r.Kind == "" {
		return NameUse
	}
	return r.Kind
}
