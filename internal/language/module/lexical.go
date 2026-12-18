package module

import "github.com/compforge/codegraph/internal/ir"

// lexicalReferenceTargets is shared by identifier uses and direct calls.
// Ambiguous retained bindings are candidates; an unrepresented binding blocks
// fallback even if a same-named declaration exists elsewhere in the module.
func (v moduleBinder) lexicalReferenceTargets(f ir.Facts, r ir.Reference) ([]Ref, ir.Confidence) {
	target, state := f.Local(r)
	if state == ir.Bound {
		return []Ref{ir.DeclarationRef(f.Path, target)}, ir.Exact
	}
	if state != ir.Candidates && (state != ir.NotApplicable || r.Receiver != "" || r.Member || v.namespaces.Reaching[f.Path].Uses == nil) {
		return nil, ir.Exact
	}
	bindings := v.namespaces.VisibleBindings(f, r.Name, r.Span, r.Space())
	var targets []Ref
	seen := map[int]bool{}
	for _, b := range bindings {
		if b.Target < 0 {
			return nil, ir.Exact
		}
		if !seen[b.Target] {
			targets = append(targets, ir.DeclarationRef(f.Path, b.Target))
			seen[b.Target] = true
		}
	}
	if len(bindings) == 1 {
		return targets, ir.Exact
	}
	return targets, ir.Constrained
}
