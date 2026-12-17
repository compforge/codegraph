package semantic

import (
	"context"
	"slices"
)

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
	Exit         map[string]DefinitionSet
	NoNormalExit bool
}

type definitionState map[FlowVariable]DefinitionSet

// +spec=A store replaces all earlier definitions of the name. At a join take
// the union of definitions from continuing paths, including absent values.
// +link=component://docs/compiler.md
// +case=component://tests/semantics/python_import_bindings_test.go
func FindReachingDefinitions(ctx context.Context, g *Graph, paths []string, limit int) error {
	if g.Index.Reaching == nil {
		g.Index.Reaching = make(map[string]ReachingDefinitions)
	}
	for _, path := range paths {
		flow := g.Flow[path]
		if len(flow.Blocks) == 0 {
			continue
		}
		inputs, err := solveForward(ctx, g, flow, forwardAnalysis[definitionState]{
			transfer: func(s definitionState, b BasicBlock) { s.apply(b, nil) },
			join:     definitionState.join,
		})
		if err != nil {
			return err
		}
		result := ReachingDefinitions{Uses: make(map[Span]DefinitionSet)}
		remaining := g.Remaining(limit)
		proofs := 0
		for at, state := range inputs {
			if state == nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			state.apply(flow.Blocks[at], result.Uses)
			if at == flow.Exit {
				result.Exit = make(map[string]DefinitionSet)
				for variable, defs := range state {
					if variable.Scope == 0 {
						result.Exit[variable.Name] = defs
					}
				}
			}
		}
		for _, defs := range result.Uses {
			proofs += len(defs.Sites)
			if proofs > remaining {
				return ErrEvidenceLimit
			}
		}
		result.NoNormalExit = result.Exit == nil
		g.proofs += proofs
		g.Index.Reaching[path] = result
	}
	return ctx.Err()
}

func (s definitionState) apply(block BasicBlock, uses map[Span]DefinitionSet) {
	if block.Barrier == InvalidateAll {
		clear(s)
	}
	for _, name := range block.UnknownWrites {
		s[name] = DefinitionSet{MayBeUnbound: true}
	}
	for _, a := range block.Accesses {
		switch a.Kind {
		case StoreName:
			s[a.Variable] = DefinitionSet{Sites: []Span{a.Span}}
		case DeleteName:
			s[a.Variable] = DefinitionSet{MayBeUnbound: true}
		case LoadName:
			if uses != nil {
				defs, ok := s[a.Variable]
				if !ok {
					defs.MayBeUnbound = true
				}
				uses[a.Span] = defs
			}
		}
	}
}

func (s definitionState) join(other definitionState, g *Graph) (bool, error) {
	changed := false
	for name, defs := range s {
		if _, ok := other[name]; !ok && !defs.MayBeUnbound {
			defs.MayBeUnbound = true
			s[name] = defs
			changed = true
		}
	}
	for name, right := range other {
		left, ok := s[name]
		if !ok {
			right.MayBeUnbound = true
			s[name] = right
			changed = true
			continue
		}
		if right.MayBeUnbound && !left.MayBeUnbound {
			left.MayBeUnbound = true
			changed = true
		}
		if len(right.Sites) > 0 {
			if err := g.chargeFlow(len(left.Sites) + len(right.Sites)); err != nil {
				return false, err
			}
			if !slices.Equal(left.Sites, right.Sites) {
				// Other blocks can still share either input slice.
				sites := slices.Concat(left.Sites, right.Sites)
				slices.SortFunc(sites, func(a, b Span) int {
					if a.Start != b.Start {
						return a.Start - b.Start
					}
					return a.End - b.End
				})
				sites = slices.Compact(sites)
				if len(sites) > len(left.Sites) {
					left.Sites = sites
					changed = true
				}
			}
		}
		s[name] = left
	}
	return changed, nil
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
