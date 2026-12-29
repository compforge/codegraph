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

	// Only unique visible imports are recorded, keyed by the original ordinal.
	CallImports, ReferenceImports map[int]DirectImport

	// Derived from Graph.Bindings in binding order, rebuilt on resume.
	BindingIndices []int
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

// IndexReferenceBinding groups lexical bindings in their original order.
// Use.Resolve gives later dispatch proofs precedence over this fallback.
func (g *Graph) IndexReferenceBinding(i int) {
	b := &g.Bindings[i]
	inputs := g.DiscoveryFor(b.Path)
	inputs.BindingIndices = append(inputs.BindingIndices, i)
	origin := b.Origin
	if origin == "" {
		origin = pkg.OriginUnknown
	}
	if len(b.Targets) > 0 {
		origin = pkg.OriginRepository
	}
	inputs.References[b.Reference].SetOrigin(origin)
}

// DirectImport preserves the visible source item even when its target is missing.
type DirectImport struct {
	Item    *Ref
	Failure string
}

// Keep this table pointer-free. Even omitted references retain an ordinal.
type ReferenceInput struct {
	Included  bool
	NonSymbol bool // The language bound this use to a value without a graph declaration.
	origin    uint8
}

// Checkpoints store the index in this table. Zero means no known origin.
var referenceOrigins = [...]pkg.TargetOrigin{pkg.OriginUnknown, pkg.OriginRepository, pkg.OriginBuiltin, pkg.OriginExternal}

func (s ReferenceInput) Origin() pkg.TargetOrigin { return referenceOrigins[s.origin] }

func (s *ReferenceInput) SetOrigin(origin pkg.TargetOrigin) {
	for i, value := range referenceOrigins {
		if value == origin {
			s.origin = uint8(i)
			return
		}
	}
}
