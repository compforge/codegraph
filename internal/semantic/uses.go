package semantic

import (
	"iter"

	"github.com/compforge/codegraph/pkg"
)

// These kinds belong to binding and lowering, not the public graph vocabulary.
// They share the open enum with public operations; package boundaries establish
// visibility, never capitalization of serialized values.
const (
	CompositeKeyUse pkg.RelationKind = "composite_key_use"
	TypeConversion  pkg.RelationKind = "type_conversion"
	NameUse         pkg.RelationKind = "name_use"
	CallTargetUse   pkg.RelationKind = "call_target_use"

	ReadWriteUse pkg.RelationKind = "read_write_use"
)

// +spec=The use budget and language resolvers consume the same in-scope candidates.
// +link=component://docs/kinds.md
func (f Facts) CandidateCalls(yield func(Call) bool) {
	for _, c := range f.Calls {
		if (f.External == nil || !f.External.Call(c)) && !yield(c) {
			return
		}
	}
}

func (p AnalysisPlan) CandidateReferences(f Facts) iter.Seq2[int, Reference] {
	return func(yield func(int, Reference) bool) {
		for i, r := range f.References {
			target, state := f.Local(r)
			if !r.Candidate(state) || p.omitReference(f, r, target, state) || f.External != nil && f.External.Reference(r, state != NotApplicable) {
				continue
			}
			if !yield(i, r) {
				return
			}
		}
	}
}

func (f Facts) CandidateTypes(yield func(TypeRelation) bool) {
	for _, h := range f.TypeRelations {
		if (f.External == nil || !f.External.TypeRelation(h)) && !yield(h) {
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

func (e Entity) IsType() bool {
	switch e.Kind {
	case pkg.Struct, pkg.Interface, pkg.Class, pkg.Type, pkg.TypeAlias, pkg.Enum, pkg.Record, pkg.Trait, pkg.Union:
		return true
	}
	return false
}

func (x *Index) isCapture(source, destination Ref) bool {
	if !source.IsDeclaration() || !destination.IsDeclaration() || source.Path != destination.Path {
		return false
	}
	f := x.Files[source.Path]
	target := f.Declarations[destination.Declaration]
	if target.Kind != "variable" && target.Kind != "constant" {
		return false
	}
	owner := func(i int) int {
		for i >= 0 {
			d := f.Declarations[i]
			if d.IsCallable() {
				return i
			}
			i = d.Parent
		}
		return -1
	}
	sourceOwner, targetOwner := owner(source.Declaration), owner(target.Parent)
	if sourceOwner < 0 || targetOwner < 0 || sourceOwner == targetOwner {
		return false
	}
	for i := f.Declarations[sourceOwner].Parent; i >= 0; i = f.Declarations[i].Parent {
		if i == targetOwner {
			return true
		}
	}
	return false
}
