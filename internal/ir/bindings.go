package ir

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
	return ConstrainAmbiguous(out)
}

func ConstrainAmbiguous(out []BindingTarget) []BindingTarget {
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
	if _, exists := g.Names[at]; exists {
		return nil
	}
	if len(b.Targets) > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	b.ValueSite = b.DeclarationSite(g.Scope.Files)
	g.Names[at] = b
	g.proofs += len(b.Targets)
	return nil
}

// Selection records lookup before filtering by read, write or invocation.
// +spec=A known receiver with no legal member blocks speculative name fallback.
// +link=component://docs/compiler.md
type Selection struct {
	// Builtin slots carry modeled signatures, including external ones.
	// The receiver identifies the origin independently of the result.
	MemberOrigin    pkg.TargetOrigin // An outside declaration can be known without a receiver type.
	BuiltinProperty *Type
	BuiltinMethod   bool // Every possible receiver selects a modeled method.
	IndexRead       bool // A unique index signature covers this key.
	OpenIndex       bool // Only open index signatures supply this lookup.
	// Parts retain the receivers of the contributing fields, including earlier writes.
	// Property identifies a literal key in the receiver's file. Operand
	// supplies the value even when the operation has no symbol target.
	Property *PropertySite
	Operand  ExpressionKey
	Writes   *MemberSources
	Optional bool // At least one alternative contributes absence instead of a key.
	Parts    []Selection
	Receiver Type
	Members  []MethodTarget
	Known    bool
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
	return s.BuiltinProperty != nil || s.Writes != nil || s.Property != nil || s.Operand.Path != "" || len(s.Members) != 0 || len(s.Parts) != 0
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

// CallableBinding identifies the function values available at a callee or callback token.
// +spec=The lexical binding survives even when an alias invokes another declaration.
// +link=component://docs/compiler.md
type CallableBinding struct {
	// Operands retain each copied member expression until inference. Two
	// receivers may instantiate the same method with different arguments.
	// A type annotation alone cannot supply a target.
	Operands []SourceLocation
	Targets  []BindingTarget
	Basis    string
}

func (b CallableBinding) SourceCount() int { return len(b.Targets) + len(b.Operands) }

func (g *Graph) BindCallable(at SourceLocation, b CallableBinding, limit int) error {
	cost := b.SourceCount()
	if _, exists := g.Callables[at]; exists || cost == 0 {
		return nil
	}
	if cost > g.Remaining(limit) {
		return ErrEvidenceLimit
	}
	g.Callables[at] = b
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
