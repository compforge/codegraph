package ir

import "github.com/compforge/codegraph/pkg"

// DiscoveryRules are properties of the language, independent of any binding.
type DiscoveryRules struct {
	TypeOnlyDeclarations   bool // Type declarations have no runtime value.
	QualifyCallDiagnostics bool // Include the receiver in unresolved call names.
}

// DiscoveryInputs belongs to one document from dependency preparation until
// DiscoverUses consumes it. Neither the rules nor the decisions enter Facts.
// +spec=Keep original reference ordinals, even for sites skipped by the binder.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
type DiscoveryInputs struct {
	Rules      DiscoveryRules
	References []ReferenceInput
}

func (g *Graph) DiscoveryFor(path string) *DiscoveryInputs {
	if g.Discovery == nil {
		g.Discovery = make(map[string]*DiscoveryInputs)
	}
	if inputs := g.Discovery[path]; inputs != nil {
		return inputs
	}
	inputs := &DiscoveryInputs{References: make([]ReferenceInput, len(g.Scope.Files[path].References))}
	g.Discovery[path] = inputs
	return inputs
}

// +spec=Link only after binding passes have finished appending to Bindings.
// Replaying in table order selects the last contribution for each occurrence.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func (g *Graph) LinkReferenceBinding(i int) {
	b := &g.Bindings[i]
	g.DiscoveryFor(b.Path).References[b.Reference].Binding = b
}

// Each reference keeps its original ordinal, even when omitted from discovery.
type ReferenceInput struct {
	Binding   *ReferenceBinding // Borrowed from Result.Bindings, including failed lookups.
	Direct    *Ref              // Unique visible import of an included reference.
	callUse   int               // One-based position in this document's Uses during discovery.
	Included  bool
	NonSymbol bool // The language bound this use to a value without a graph declaration.
	fallback  uint8
}

// Invocation borrows the call that used this reference as its callee.
func (g *Graph) Invocation(s ReferenceInput) *Use {
	if s.callUse == 0 {
		return nil
	}
	return &g.Uses[s.Binding.Path][s.callUse-1]
}

// Only the environment or a member selection needs separate evidence.
// A repository origin always requires targets on the lexical binding.
var fallbackOrigins = [...]pkg.TargetOrigin{pkg.OriginUnknown, pkg.OriginBuiltin, pkg.OriginExternal}

func (s ReferenceInput) Origin() pkg.TargetOrigin {
	if b := s.Binding; b != nil {
		if len(b.Targets) > 0 {
			return pkg.OriginRepository
		}
		if b.Origin.OutsideRepository() {
			return b.Origin
		}
	}
	return fallbackOrigins[s.fallback]
}

func (s *ReferenceInput) SetFallback(origin pkg.TargetOrigin) {
	for i, value := range fallbackOrigins {
		if value == origin {
			s.fallback = uint8(i)
			return
		}
	}
}
