package module

import "github.com/compforge/codegraph/internal/semantic"

// lexicalReferenceTargets is shared by identifier uses and direct calls.
// Ambiguous retained bindings are candidates; an unrepresented binding blocks
// fallback even if a same-named declaration exists elsewhere in the module.
func (v moduleBinder) lexicalReferenceTargets(f semantic.Facts, r semantic.Reference) ([]Ref, semantic.Confidence) {
	target, state := f.Local(r)
	if state == semantic.Bound {
		return []Ref{semantic.DeclarationRef(f.Path, target)}, semantic.Exact
	}
	if state != semantic.Candidates && (state != semantic.NotApplicable || r.Receiver != "" || r.Member || v.namespaces.Reaching[f.Path].Uses == nil) {
		return nil, semantic.Exact
	}
	bindings := v.namespaces.VisibleBindings(f, r.Name, r.Span, r.Space())
	var targets []Ref
	seen := map[int]bool{}
	for _, b := range bindings {
		if b.Target < 0 {
			return nil, semantic.Exact
		}
		if !seen[b.Target] {
			targets = append(targets, semantic.DeclarationRef(f.Path, b.Target))
			seen[b.Target] = true
		}
	}
	if len(bindings) == 1 {
		return targets, semantic.Exact
	}
	return targets, semantic.Constrained
}
