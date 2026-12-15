package module

import "github.com/compforge/codegraph/internal/analysis"

// lexicalReferenceTargets is shared by identifier uses and direct calls.
// Ambiguous retained bindings are candidates; an unrepresented binding blocks
// fallback even if a same-named declaration exists elsewhere in the module.
func lexicalReferenceTargets(f analysis.Facts, r analysis.Reference) ([]Ref, analysis.Confidence) {
	target, state := f.Local(r)
	if state == analysis.Bound {
		return []Ref{analysis.DeclarationRef(f.Path, target)}, analysis.Exact
	}
	if state != analysis.Candidates {
		return nil, analysis.Exact
	}
	bindings := f.Lexical.Lookup(r.Name, r.Span)
	var targets []Ref
	seen := map[int]bool{}
	for _, b := range bindings {
		if !seen[b.Target] {
			targets = append(targets, analysis.DeclarationRef(f.Path, b.Target))
			seen[b.Target] = true
		}
	}
	return targets, analysis.Constrained
}
