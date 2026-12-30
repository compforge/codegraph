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
// +link=component://docs/backend/kinds.md
func (r ResolutionContext) CandidateCalls(f Facts) iter.Seq[Call] {
	external := r.External[f.Path]
	return func(yield func(Call) bool) {
		for _, c := range f.Calls {
			if (external == nil || !external.CallOrigin(c).OutsideRepository()) && !yield(c) {
				return
			}
		}
	}
}

func (r ResolutionContext) CandidateReferences(f Facts, plan AnalysisPlan) iter.Seq2[int, LexicalMatch] {
	external := r.External[f.Path]
	return func(yield func(int, LexicalMatch) bool) {
		for i, ref := range f.References {
			local := f.lookupReference(ref)
			target, state := local.Target, local.State
			if !ref.Candidate(state) || plan.OmitReference(f, ref, target, state) {
				continue
			}
			if external != nil && external.ReferenceOrigin(ref, state != NotApplicable).OutsideRepository() {
				continue
			}
			if !yield(i, local) {
				return
			}
		}
	}
}

func (r ResolutionContext) TypeRelationOrigin(path string, h TypeRelation) pkg.TargetOrigin {
	if external := r.External[path]; external != nil {
		return external.TypeRelationOrigin(h)
	}
	return pkg.OriginUnknown
}

func (r ResolutionContext) CandidateTypes(f Facts) iter.Seq[TypeRelation] {
	return func(yield func(TypeRelation) bool) {
		for _, h := range f.TypeRelations {
			if !r.TypeRelationOrigin(f.Path, h).OutsideRepository() && !yield(h) {
				return
			}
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
