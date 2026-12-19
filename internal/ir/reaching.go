package ir

import (
	"slices"
)

// DefinitionSet identifies writes by their token in this file. A missing
// definition on even one incoming path precludes a definite binding.
type DefinitionSet struct {
	Sites        []Span
	MayBeUnbound bool
}

// CaptureSite retains the outer definitions until membership is known.
// Only reads of objects with writes need a member stability check.
type CaptureSite struct {
	Point       FlowPoint
	Definitions DefinitionSet
}

// ReachingDefinitions separates reads within a body from the values visible
// to consumers of the module. Neither contains cross-document targets.
type ReachingDefinitions struct {
	Uses         map[Span]DefinitionSet
	Members      MemberFlow
	Reachable    []bool               // Live blocks for subsequent member analysis.
	Creations    map[Span]CaptureSite // Unique creation points keyed by deferred read.
	Exit         map[string]DefinitionSet
	NoNormalExit bool
}

func (g *Graph) RecordReaching(path string, result ReachingDefinitions, proofs int) {
	if g.Index.Reaching == nil {
		g.Index.Reaching = make(map[string]ReachingDefinitions)
	}
	g.Index.Reaching[path] = result
	g.proofs += proofs
}

// Contains matches a source definition even when the grammar gives only
// the statement span for an import.
func (d DefinitionSet) Contains(b Binding) bool {
	site := b.NameSite
	if site.End == 0 {
		site = b.Span
	}
	return slices.Contains(d.Sites, site)
}

// VisibleBindings first decides lexical ownership, then selects writes
// within that execution. A deferred body cannot read its caller's state
// at the point where the body was defined.
func (x *Index) VisibleBindings(f Facts, name string, at Span, space BindingSpace) []Binding {
	if f.Lexical == nil {
		return nil
	}
	bs := f.Lexical.LookupIn(name, at, space)
	reaching, tracked := x.Reaching[f.Path]
	// A single declaration keeps its storage identity across writes.
	// Its value consumers read Uses directly.
	if !tracked || len(bs) == 0 || len(bs) == 1 && bs[0].Kind != "import" {
		return bs
	}
	defs, known := reaching.Uses[at]
	if bs[0].Scope != f.Lexical.ScopeAt(at) {
		// Only a completed module binding can be shared with a later body.
		defs, known = reaching.Exit[name]
		for _, b := range bs {
			if b.Scope != 0 || b.End > at.Start {
				known = false
				break
			}
		}
	}
	// Unknown execution order cannot justify an overwrite. A proven
	// unbound path also rules out a definite import, even a single one.
	if !known {
		if len(bs) > 1 && HasImport(bs) {
			return nil
		}
		return bs
	}
	if defs.MayBeUnbound && HasImport(bs) {
		return nil
	}
	selected := bs[:0]
	for _, b := range bs {
		if defs.Contains(b) {
			selected = append(selected, b)
		}
	}
	return selected
}
