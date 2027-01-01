package ir

import "github.com/compforge/codegraph/pkg"

// DiscoveryRules are properties of the language, independent of any binding.
type DiscoveryRules struct {
	TypeOnlyDeclarations   bool // Type declarations have no runtime value.
	QualifyCallDiagnostics bool // Include the receiver in unresolved call names.
}

// DiscoveryInputs belongs to one document from name binding until
// DiscoverUses consumes it. Neither the rules nor the decisions enter Facts.
// +spec=Keep original reference ordinals, even for sites skipped by the binder.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
type DiscoveryInputs struct {
	Rules      DiscoveryRules
	References []ReferenceInput
	// Only member reads with a proven deferred namespace need an extra link.
	deferredQualifiers map[int]Ref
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

// +spec=Keep the latest contribution by index while Bindings can grow.
// Checkpoint replay links the same entries in table order.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func (g *Graph) linkReferenceBinding(i int) {
	b := &g.Bindings[i]
	g.DiscoveryFor(b.Path).References[b.Reference].binding = i + 1
}

// Each reference keeps its original ordinal, even when omitted from discovery.
type ReferenceInput struct {
	binding   int  // One-based position in Result.Bindings, including failed lookups.
	Direct    *Ref // Unique visible import of an included reference.
	callUse   int  // One-based position in this document's Uses during discovery.
	Included  bool
	NonSymbol bool // The language bound this use to a value without a graph declaration.
	fallback  uint8
}

// BindingFor borrows a reference's latest binding until the next Bind.
func (g *Graph) BindingFor(s ReferenceInput) *ReferenceBinding {
	if s.binding == 0 {
		return nil
	}
	return &g.Bindings[s.binding-1]
}

// CalleeImport borrows the direct import decision of an included callee
// reference. A nil import is also a decision. The name may be shadowed.
// +spec=Use the syntax link even when an external name has no lexical binding.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func (d *DiscoveryInputs) CalleeImport(c Call) (*Ref, bool) {
	if !c.Imported || c.Receiver != "" || c.CalleeReference == 0 {
		return nil, false
	}
	ref := &d.References[c.CalleeReference-1]
	return ref.Direct, ref.Included
}

// ReceiverQualifier shares the receiver's import decision, including a
// shadowed name or an imported instance that cannot qualify a module call.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func (d *DiscoveryInputs) ReceiverQualifier(x *Graph, path string, c Call) (*Ref, bool) {
	if c.ReceiverReference == 0 {
		return nil, false
	}
	ref := &d.References[c.ReceiverReference-1]
	if !ref.Included {
		return nil, false
	}
	if ref.Direct == nil || !x.namespaceImport(path, *ref.Direct) {
		return nil, true
	}
	return ref.Direct, true
}

// RecordDeferredQualifier keeps the namespace proof for a member read
// before the lexical tables are released. It is not a direct navigation target.
// +link=component://docs/ir/README.md#导入完整性
func (d *DiscoveryInputs) RecordDeferredQualifier(g *Graph, f Facts, i int) {
	r := f.References[i]
	span, ok := f.MemberReceivers[r.Span]
	if !ok {
		return
	}
	ref := g.namespaceQualifier(f, r.Receiver, span)
	if ref == nil || g.Nodes[*ref].Binding.ModuleStatus() != ModuleDeferred {
		return
	}
	if d.deferredQualifiers == nil {
		d.deferredQualifiers = make(map[int]Ref)
	}
	d.deferredQualifiers[i] = *ref
}

// Invocation borrows the call that used this reference as its callee.
func (g *Graph) Invocation(s ReferenceInput) *Use {
	if s.callUse == 0 {
		return nil
	}
	return &g.Uses[g.BindingFor(s).Path][s.callUse-1]
}

// Only the environment or a member selection needs separate evidence.
// A repository origin always requires targets on the lexical binding.
var fallbackOrigins = [...]pkg.TargetOrigin{pkg.OriginUnknown, pkg.OriginBuiltin, pkg.OriginExternal}

func (g *Graph) ReferenceOrigin(s ReferenceInput) pkg.TargetOrigin {
	if b := g.BindingFor(s); b != nil {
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
