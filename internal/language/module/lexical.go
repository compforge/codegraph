package module

import "github.com/compforge/codegraph/internal/semantic"

// lexicalReferenceTargets is shared by identifier uses and direct calls.
// Ambiguous retained bindings are candidates; an unrepresented binding blocks
// fallback even if a same-named declaration exists elsewhere in the module.
func lexicalReferenceTargets(f semantic.Facts, r semantic.Reference) ([]Ref, semantic.Confidence) {
	target, state := f.Local(r)
	if state == semantic.Bound {
		return []Ref{semantic.DeclarationRef(f.Path, target)}, semantic.Exact
	}
	if state != semantic.Candidates {
		return nil, semantic.Exact
	}
	bindings := f.Lexical.LookupIn(r.Name, r.Span, r.Space())
	var targets []Ref
	seen := map[int]bool{}
	for _, b := range bindings {
		if !seen[b.Target] {
			targets = append(targets, semantic.DeclarationRef(f.Path, b.Target))
			seen[b.Target] = true
		}
	}
	return targets, semantic.Constrained
}
