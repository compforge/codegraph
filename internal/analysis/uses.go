package analysis

import "github.com/compforge/codegraph/pkg"

// These kinds belong to binding and lowering, not the public graph vocabulary.
// They share the open enum with public operations; package boundaries establish
// visibility, never capitalization of serialized values.
const (
	CompositeKeyUse pkg.RelationKind = "composite_key_use"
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

func (f Facts) CandidateReferences(yield func(int, Reference) bool) {
	for i, r := range f.References {
		_, state := f.Local(r)
		if !r.Candidate(state) || f.External != nil && f.External.Reference(r, state != NotApplicable) {
			continue
		}
		if !yield(i, r) {
			return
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

// A conversion belongs to the current binding, never to reusable syntax facts.
// Key by the callee token so nested expressions keep their own operations.
func (x *Index) RecordConversion(path string, name Span) {
	if x.conversions == nil {
		x.conversions = map[SourceLocation]bool{}
	}
	x.conversions[SourceLocation{Path: path, Span: name}] = true
}

func (x *Index) IsConversion(path string, call Call) bool {
	return x.conversions[SourceLocation{Path: path, Span: call.NameSpan}]
}

// Lower resolves intermediate operations only after every language has bound
// its names. Intermediate operations never enter the semantic relation index.
// +spec=Binding-only records do not consume relation or graph-object budgets.
// +link=component://docs/kinds.md
func (x *Index) Lower(e Edge) {
	kind := e.Kind
	switch kind {
	case ReadWriteUse:
		e.Kind = pkg.Reads
		x.Lower(e)
		e.Kind = pkg.Writes
		x.Lower(e)
		return
	case NameUse, CallTargetUse, CompositeKeyUse:
		kind = pkg.Reads
		if x.Entities[e.Target].IsType() && (e.Kind == CallTargetUse || x.Files[e.Path].Language == "go") {
			kind = pkg.UsesType
		}
		if e.Kind == CallTargetUse && e.Target.IsDeclaration() && x.Files[e.Target.Path].Declarations[e.Target.Declaration].IsCallable() {
			// Calls already establish this dependency. Unsupported dynamic calls still
			// retain a value dependency rather than silently losing a resolved target.
			for _, call := range x.callSites[e.Source] {
				if call.Target == e.Target && call.Path == e.Path && call.Span.Start <= e.Span.Start && call.Span.End >= e.Span.End {
					return
				}
			}
		}
	}
	e.Kind = kind
	x.Add(e)
	if (kind == pkg.Reads || kind == pkg.Writes) && x.isCapture(e) {
		e.Kind = pkg.Captures
		x.Add(e)
	}
}

func (x *Index) isCapture(e Edge) bool {
	if !e.Source.IsDeclaration() || !e.Target.IsDeclaration() || e.Source.Path != e.Target.Path {
		return false
	}
	f := x.Files[e.Source.Path]
	target := f.Declarations[e.Target.Declaration]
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
	sourceOwner, targetOwner := owner(e.Source.Declaration), owner(target.Parent)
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
