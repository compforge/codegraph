package ir

import "slices"

// DefinitionSet identifies writes by their token in this file. A missing
// definition on even one incoming path precludes a definite binding.
type DefinitionSet struct {
	Sites        []Span
	MayBeUnbound bool
}

// ReachingDefinitions separates reads within a body from the values visible
// to consumers of the module. Neither contains cross-document targets.
type ReachingDefinitions struct {
	Uses         map[Span]DefinitionSet
	Snapshots    map[FlowAccess]DefinitionSet
	Exit         map[string]DefinitionSet
	NoNormalExit bool
}

// ReachingCache shares solutions only between prefixes of one request.
// Each path identifies one immutable document under one analysis plan.
type ReachingCache map[string]ReachingSolution

// ReachingSolution records the call writes that can change the fixed point.
// Its result has no cross-document targets. Replaying its logical costs
// keeps the same limits effective regardless of publication order.
type ReachingSolution struct {
	Effects       []CallWrite
	Result        ReachingDefinitions
	Steps, Proofs int
}

type CallWrite struct {
	Site  Span
	Write FlowAccess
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
	return x.ReachingBindings(f, name, at, f.Lexical.LookupIn(name, at, space))
}

// ReachingBindings selects visible writes from a borrowed lexical lookup.
func (x *Index) ReachingBindings(f Facts, name string, at Span, bs []Binding) []Binding {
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
	// LookupIn can borrow the shared lexical table across concurrent builds.
	if len(bs) == 1 {
		if defs.Contains(bs[0]) {
			return bs
		}
		return nil
	}
	var selected []Binding
	for _, b := range bs {
		if defs.Contains(b) {
			selected = append(selected, b)
		}
	}
	return selected
}
