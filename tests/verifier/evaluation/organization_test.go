package evaluation_test

import (
	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/verifier/oracle"
)

func compareOrganizations(e *evaluation, o *oracle.Snapshot, a observed, nodeKeys map[string]string) {
	if o.Organizations == nil {
		return
	}
	docs := map[string]string{}
	for _, n := range a.Nodes {
		if n.Kind == cg.DocumentNodeKind && n.Location != nil {
			docs[n.ID] = n.Location.Path
			nodeKeys[n.ID] = "file:" + n.Location.Path
		}
	}
	contributions := map[string]map[string]bool{}
	for _, r := range a.Relations {
		if r.Kind == cg.Declares && docs[r.Source] != "" {
			if contributions[r.Target] == nil {
				contributions[r.Target] = map[string]bool{}
			}
			contributions[r.Target][docs[r.Source]] = true
		}
	}
	found := map[string]bool{}
	for _, n := range a.Nodes {
		if n.Location != nil || n.Kind == cg.DirectoryNodeKind {
			continue
		}
		match := ""
		for id, u := range o.Organizations {
			if n.Kind != u.Kind || n.Name != u.Name || n.QualifiedName != u.QualifiedName || len(contributions[n.ID]) != len(u.Contributions) {
				continue
			}
			same := true
			for path := range u.Contributions {
				if !contributions[n.ID][path] {
					same = false
				}
			}
			if same {
				match = id
				break
			}
		}
		m := e.metric("organizations/" + string(n.Kind))
		if match == "" || found[match] {
			m.Unexpected++
			e.Findings = append(e.Findings, finding{Category: "unexpected_organization", Actual: n.QualifiedName})
		} else {
			found[match] = true
			nodeKeys[n.ID] = match
		}
	}
	for id, u := range o.Organizations {
		m := e.metric("organizations/" + string(u.Kind))
		m.Expected++
		if found[id] {
			m.Found++
		} else {
			e.Findings = append(e.Findings, finding{Category: "missing_organization", Expected: id})
		}
	}
}
func compareSemanticRelations(e *evaluation, o *oracle.Snapshot, a observed, nodeKeys map[string]string) {
	if o.Organizations == nil {
		return
	}
	organizationNodes := map[string]bool{}
	sourceItems := map[string]bool{}
	for _, n := range a.Nodes {
		if n.Kind.IsOccurrence() || n.Kind == cg.Import || n.Kind == cg.Export {
			sourceItems[n.ID] = true
		}
		if n.Location == nil && n.Kind != cg.DirectoryNodeKind {
			organizationNodes[n.ID] = true
		}
	}
	importMetric := func(r oracle.Relation) *measurement {
		paths := o.Organizations[r.Target].Contributions
		if len(paths) != 1 {
			return nil
		}
		for path := range paths {
			return e.metric("boundary/" + o.Boundary(r.Site.Path, path) + "/imports")
		}
		return nil
	}
	occurrenceMetric := func(r oracle.Relation) *measurement {
		if r.Kind == cg.Declares && o.Declarations[r.Target].Reason == "object_property" {
			return e.metric("relation_occurrences/declares/object_property")
		}
		return e.metric("relation_occurrences/" + string(r.Kind))
	}
	truth := map[string]oracle.Relation{}
	for _, r := range o.Relations {
		truth[oracle.RelationKey(r)] = r
	}
	found := map[string]bool{}
	for _, r := range a.Relations {
		if r.Kind == cg.LocatedIn {
			continue // Physical paths are independent of language organization.
		}
		// This oracle compares declaration-level relations, not source-item projections.
		if sourceItems[r.Source] {
			e.Unassessed["source_relation/"+string(r.Kind)]++
			continue
		}
		if r.Kind == cg.Imports && !organizationNodes[r.Target] {
			e.Unassessed["relation/imports_symbol_or_boundary"]++
			continue
		}
		source, target := nodeKeys[r.Source], nodeKeys[r.Target]
		at := location(r.Location)
		got := oracle.Relation{Source: source, Target: target, Kind: r.Kind, Site: at}
		key := oracle.RelationKey(got)
		if r.Kind == cg.Imports {
			// Compiler/tokenizer import ranges differ. Normalize only same-endpoint,
			// nested ranges. A sibling import occurrence can never satisfy this one.
			for k, w := range truth {
				if w.Kind == r.Kind && w.Source == source && w.Target == target && w.Site.Path == at.Path && (w.Site.Start <= at.Start && w.Site.End >= at.End || at.Start <= w.Site.Start && at.End >= w.Site.End) {
					key = k
					break
				}
			}
		}
		if _, ok := truth[key]; ok {
			if found[key] {
				occurrenceMetric(got).Unexpected++
			}
			found[key] = true
			continue
		}
		// Imports to external/unresolved targets and runtime call targets have no
		// independent answer in this profile; keep that boundary explicit.
		assessed := r.Kind == cg.Declares || r.Kind == cg.Contains || r.Kind == cg.InNamespace
		if r.Kind == cg.Imports {
			for _, w := range o.Relations {
				if w.Kind == r.Kind && w.Site.Path == at.Path && w.Site.Start <= at.End && w.Site.End >= at.Start {
					if m := importMetric(w); m != nil {
						m.Unexpected++
					}
					assessed = true
				}
			}
		}
		if r.Kind == cg.Calls || r.Kind == oracle.References {
			uses := o.Calls
			if r.Kind == oracle.References {
				uses = o.References
			}
			assessed = uses[at.Key()].Class == "internal"
		}
		if assessed {
			occurrenceMetric(got).Unexpected++
			e.Findings = append(e.Findings, finding{Category: "unexpected_relation/" + string(r.Kind), Site: at, Actual: source + " -> " + target})
		} else {
			e.Unassessed["relation/"+string(r.Kind)]++
		}
	}
	for key, r := range truth {
		if r.Kind == cg.Imports {
			if m := importMetric(r); m != nil {
				m.Expected++
				if found[key] {
					m.Found++
				}
			}
		}
		m := occurrenceMetric(r)
		m.Expected++
		if found[key] {
			m.Found++
		} else {
			e.Findings = append(e.Findings, finding{Category: "missing_relation/" + string(r.Kind), Site: r.Site, Expected: r.Source + " -> " + r.Target})
		}
	}
}
