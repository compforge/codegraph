package ir

import "github.com/compforge/codegraph/pkg"

func (x *Result) UniqueBindingTargets(targets []BindingTarget) []BindingTarget {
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
	return x.ConstrainAmbiguous(out)
}

func (x *Result) ambiguous(targets []BindingTarget) bool {
	for i := 1; i < len(targets); i++ {
		if !x.sameTarget(targets[0].Ref, targets[i].Ref) {
			return true
		}
	}
	return false
}

func (x *Result) ConstrainAmbiguous(out []BindingTarget) []BindingTarget {
	if x.ambiguous(out) {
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

// DeclarationSite identifies the type operand shared by value loads and
// type queries. Only an immutable export supplies a remote initializer.
func (b NameBinding) DeclarationSite(files map[string]Facts) SourceLocation {
	if len(b.Targets) == 1 && b.Targets[0].IsDeclaration() {
		target := b.Targets[0]
		d := files[target.Path].Declarations[target.Declaration]
		if d.ImmutableBinding {
			return SourceLocation{Path: target.Path, Span: d.NameSpan}
		}
	}
	return b.ValueSite
}

// NameBindings indexes operands by document. Targets and value sites may
// refer to other documents, so only the lookup key drops the path.
type NameBindings map[string]map[Span]NameBinding

func (n NameBindings) At(at SourceLocation) NameBinding { return n[at.Path][at.Span] }

// Lookup distinguishes an empty binding from a site not yet visited.
func (n NameBindings) Lookup(at SourceLocation) (NameBinding, bool) {
	b, ok := n[at.Path][at.Span]
	return b, ok
}

func (n NameBindings) All(yield func(SourceLocation, NameBinding) bool) {
	for path, entries := range n {
		for span, binding := range entries {
			if !yield(SourceLocation{Path: path, Span: span}, binding) {
				return
			}
		}
	}
}

// BindName charges each retained operand once, including ambiguous targets.
func (g *Graph) BindName(at SourceLocation, b NameBinding, limit int) error {
	entries := g.Resolution.Names[at.Path]
	if _, exists := entries[at.Span]; exists {
		return nil
	}
	if len(b.Targets) > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	b.ValueSite = b.DeclarationSite(g.Scope.Files)
	if entries == nil {
		entries = make(map[Span]NameBinding)
		g.Resolution.Names[at.Path] = entries
	}
	entries[at.Span] = b
	g.proofs += len(b.Targets)
	return nil
}

// Selection records lookup before filtering by read, write or invocation.
// +spec=A known receiver with no legal member blocks speculative name fallback.
// +link=component://docs/compiler/README.md
type Selection struct {
	// ProjectedOperand means every reaching receiver was checked at its
	// actual source. The selected member itself can still be overwritten.
	ProjectedOperand bool
	MemberOrigin     pkg.TargetOrigin // An outside declaration can be known without a receiver type.
	ExternalProperty bool             // A declared property can be read even when its result type is unknown.
	ExternalCallable bool             // Every receiver proves the call is outside the repository.
	// Parts retain the receivers of the contributing fields, before operation filtering.
	// Property identifies the checker-selected literal key in the receiver's file.
	Property *PropertySite
	Parts    []Selection
	Receiver Type
	Members  []MethodTarget
	Known    bool // A known empty selection can rule out name fallback even without a receiver type.
}

// PartsKind separates the origins of a field from the type of the object.
// A single object can collect alternative values through conditional copies.
func (s Selection) PartsKind() CompositionKind {
	if c := s.Receiver.Compound; c != nil {
		return c.Kind
	}
	return Union
}

// A selected value may have no declaration of its own.
func (s Selection) HasResult() bool {
	return s.ExternalProperty || s.Property != nil || len(s.Members) != 0 || len(s.Parts) != 0
}

// DeferSelector leaves a reference for type-directed lookup. Qualified
// imports have already been handled by name binding.
func (g *Graph) DeferSelector(path string, ordinal int) {
	g.Preparation.MemberUses[path] = append(g.Preparation.MemberUses[path], ordinal)
}

// ReferenceBinding identifies an occurrence by document and ordinal. A
// failed proof retains the occurrence and reason without inventing a target.
type ReferenceBinding struct {
	Path          string
	Reference     int
	Operation     pkg.RelationKind
	Origin        pkg.TargetOrigin // A checked outside declaration without a repository target.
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
	b.State = out.TargetState(b.Targets)
	if b.State != Unresolved {
		b.Reason = ""
	}
	if r.AliasTarget && b.Operation == pkg.UsesType && r.Owner >= 0 && len(b.Targets) > 0 {
		out.bindTypeAlias(DeclarationRef(f.Path, r.Owner), r.Span, b.Targets)
		if err := out.Err(); err != nil {
			return err
		}
	}
	// A candidate count is a capacity hint, not a requirement to allocate
	// a result table during declaration or hierarchy analysis.
	if out.Bindings == nil && out.Preparation.BindingCapacity > 0 {
		out.Bindings = make([]ReferenceBinding, 0, out.Preparation.BindingCapacity)
	}
	out.Bindings = append(out.Bindings, b)
	out.linkReferenceBinding(len(out.Bindings) - 1)
	out.proofs += len(b.Targets)
	return nil
}

// CallableBinding records named function targets. Go needs these before
// inferring call results. Module adapters resolve them at dispatch.
// +spec=The lexical binding survives even when an alias invokes another declaration.
// +link=component://docs/compiler/README.md
type CallableBinding struct {
	Targets []BindingTarget
	Basis   string
}

func (g *Graph) BindCallable(at SourceLocation, b CallableBinding, limit int) error {
	cost := len(b.Targets)
	if _, exists := g.Resolution.Callables[at]; exists || cost == 0 {
		return nil
	}
	if cost > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	if g.Resolution.Callables == nil {
		g.Resolution.Callables = make(map[SourceLocation]CallableBinding)
	}
	g.Resolution.Callables[at] = b
	g.proofs += cost
	return nil
}

func (b CallableBinding) Proofs() []UseBinding {
	if len(b.Targets) == 0 {
		return nil
	}
	proofs := make([]UseBinding, 0, len(b.Targets))
	for _, t := range b.Targets {
		proofs = append(proofs, UseBinding{Target: t.Ref, Evidence: Evidence{Confidence: t.Confidence, Basis: b.Basis}})
	}
	return proofs
}

func (g *Graph) ProofCount() int { return g.proofs }
