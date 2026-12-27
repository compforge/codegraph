package module

import "github.com/compforge/codegraph/internal/compiler/ir"

// lexicalReferenceTargets keeps each visible declaration as a navigation target.
// Ambiguous retained bindings are candidates; an unrepresented binding blocks
// fallback even if a same-named declaration exists elsewhere in the module.
func (v moduleBinder) lexicalReferenceTargets(f ir.Facts, r ir.Reference) []bindingTarget {
	target, state := f.Local(r)
	if state == ir.Bound {
		return []bindingTarget{{Ref: ir.DeclarationRef(f.Path, target), Confidence: ir.Exact}}
	}
	if state != ir.Candidates && (state != ir.NotApplicable || r.Receiver != "" || r.Member || v.namespaces.Reaching[f.Path].Uses == nil) {
		return nil
	}
	bindings := v.namespaces.VisibleBindings(f, r.Name, r.Span, r.Space())
	targets := make([]bindingTarget, 0, len(bindings))
	for _, b := range bindings {
		if b.Target < 0 {
			return nil
		}
		targets = append(targets, bindingTarget{Ref: ir.DeclarationRef(f.Path, b.Target), Confidence: ir.Exact})
	}
	return v.namespaces.UniqueBindingTargets(targets)
}
