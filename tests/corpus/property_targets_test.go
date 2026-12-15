package corpus_test

import cg "github.com/compforge/codegraph"

// Compare the compiler's unique property targets by identifier span.
// This independent slice includes properties outside the declaration
// contract. A missing edge and an edge to the wrong declaration differ.
func comparePropertyTargets(e *evaluation, o *oracle, a observed, nodeKeys map[string]string) {
	expected := map[string]string{}
	for key, r := range o.References {
		if d, ok := o.Declarations[r.Target]; ok && d.Kind == cg.Property && d.Reason == "property" {
			expected[key] = d.NameSite.key()
		}
	}
	if len(expected) == 0 {
		return
	}
	m := e.metric("property_targets/all")
	m.Expected = len(expected)
	// TypeScript includes trailing punctuation in a property declaration.
	// Only binding identity uses the name token. Keep declaration scoring
	// above strict about both kind and full span.
	for _, n := range a.Nodes {
		if (n.Kind != cg.Property && n.Kind != cg.Field) || n.NameLocation == nil {
			continue
		}
		key := location(*n.NameLocation).key()
		if d, ok := o.Declarations[key]; ok && d.Kind == cg.Property && d.Reason == "property" && n.Name == d.Name {
			nodeKeys[n.ID] = key
		}
	}
	found := map[string]bool{}
	for _, r := range a.Relations {
		if r.Kind != cg.References {
			continue
		}
		site := location(r.Location)
		key := site.key()
		want, ok := expected[key]
		if !ok {
			continue
		}
		if nodeKeys[r.Target] != want {
			m.Unexpected++
		} else if !found[key] {
			m.Found++
			found[key] = true
		}
	}
}
