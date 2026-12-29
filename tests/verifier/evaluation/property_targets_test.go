package evaluation_test

import (
	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

// Compare the compiler's unique property targets by identifier span.
// This independent slice includes properties outside the declaration
// contract. A missing edge and an edge to the wrong declaration differ.
func comparePropertyTargets(e *evaluation, o *oracle.Snapshot, a observed, nodeKeys map[string]string) {
	expected := map[string]string{}
	for key, r := range o.References {
		if d, ok := o.Declarations[r.Target]; ok && d.Kind == cg.Property && d.Reason == "property" {
			expected[key] = d.NameSite.Key()
		}
	}
	if len(expected) == 0 {
		return
	}
	m := e.metric("property_targets/all")
	m.Expected = len(expected)
	found := map[string]bool{}
	for _, r := range a.Relations {
		if r.Kind != oracle.References {
			continue
		}
		at := location(r.Location)
		key := at.Key()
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

func indexMemberSites(o *oracle.Snapshot, a observed, nodeKeys map[string]string) {
	// TypeScript includes trailing punctuation in property and method
	// signatures. Compare the declared name token only for reference identity.
	// Full declaration kind and span scoring remain strict.
	for _, n := range a.Nodes {
		if n.NameLocation == nil || (n.Kind != cg.Property && n.Kind != cg.Field && n.Kind != cg.Method) {
			continue
		}
		key := location(*n.NameLocation).Key()
		d, ok := o.Declarations[key]
		if !ok || n.Name != d.Name {
			continue
		}
		if n.Kind == cg.Method {
			if d.Kind == cg.Method && d.Reason == "method_signature" {
				nodeKeys[n.ID] = key
			}
		} else if (d.Kind == cg.Property && d.Reason == "property") || (n.Kind == cg.Field && d.ParameterProperty) {
			nodeKeys[n.ID] = key
		}
	}
}
