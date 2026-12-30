package ir

import "github.com/compforge/codegraph/pkg"

func (x *Index) UniqueBindingTargets(targets []BindingTarget) []BindingTarget {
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

func (x *Index) ambiguous(targets []BindingTarget) bool {
	for i := 1; i < len(targets); i++ {
		if !x.sameTarget(targets[0].Ref, targets[i].Ref) {
			return true
		}
	}
	return false
}

func (x *Index) ConstrainAmbiguous(out []BindingTarget) []BindingTarget {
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

// BindName charges each retained operand once, including ambiguous targets.
func (g *Graph) BindName(at SourceLocation, b NameBinding, limit int) error {
	if _, exists := g.Resolution.Names[at]; exists {
		return nil
	}
	if len(b.Targets) > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	b.ValueSite = b.DeclarationSite(g.Scope.Files)
	g.Resolution.Names[at] = b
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
	out.indexCallee(f.Path, r, len(out.Bindings))
	b.State = out.Index.TargetState(b.Targets)
	if b.State != Unresolved {
		b.Reason = ""
	}
	// +spec=Preserve the named declaration on each hop. The ordinary type
	// use still owns the occurrence and the sole dependency contribution.
	// +link=component://docs/compiler/analysis.md#直接类型别名
	if r.AliasTarget && b.Operation == pkg.UsesType && r.Owner >= 0 && len(b.Targets) == 1 {
		source, target := DeclarationRef(f.Path, r.Owner), b.Targets[0]
		if out.Index.Entities[source].Kind == pkg.TypeAlias && target.IsDeclaration() && out.Index.Entities[target.Ref].IsType() {
			out.Index.Add(Edge{Source: source, Target: target.Ref, Kind: pkg.Aliases, Path: f.Path, Span: r.Span, Basis: "type_alias", Confidence: target.Confidence})
			if err := out.Index.Err(); err != nil {
				return err
			}
		}
	}
	out.Bindings = append(out.Bindings, b)
	out.proofs += len(b.Targets)
	return nil
}

// The syntax identifies a callee even if binding later classifies a conversion.
func (out *Graph) indexCallee(path string, r Reference, id int) {
	if r.UseKind() == CallTargetUse {
		if out.Classification.callees == nil {
			out.Classification.callees = map[SourceLocation]int{}
		}
		out.Classification.callees[SourceLocation{Path: path, Span: r.Span}] = id
	}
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
		proofs = append(proofs, UseBinding{Target: t.Ref, Confidence: t.Confidence, Basis: b.Basis})
	}
	return proofs
}

func (g *Graph) ProofCount() int { return g.proofs }
