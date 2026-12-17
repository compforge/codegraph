package semantic

import (
	"context"
	"maps"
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
		result := ReachingDefinitions{Uses: make(map[Span]DefinitionSet)}
		exits := make([]definitionState, len(flow.Blocks))
		for i, block := range flow.Blocks {
			if err := ctx.Err(); err != nil {
				return err
			}
			state := definitionState{}
			for j, edge := range block.Incoming {
				in := exits[edge.From]
				if err := g.Values.charge(len(in)); err != nil {
					return err
				}
				if j == 0 {
					state = maps.Clone(in)
				} else {
					if err := state.join(in, &g.Values); err != nil {
						return err
					}
				}
			}
			for _, name := range block.UnknownWrites {
				state[name] = DefinitionSet{MayBeUnbound: true}
			}
			for _, access := range block.Accesses {
				if access.Kind != LoadName {
					if access.Kind == DeleteName {
						state[access.Variable] = DefinitionSet{MayBeUnbound: true}
					} else {
						state[access.Variable] = DefinitionSet{Sites: []Span{access.Span}}
					}
					continue
				}
				defs, ok := state[access.Variable]
				if !ok {
					defs.MayBeUnbound = true
				}
				if len(defs.Sites) > g.Remaining(limit) {
					return ErrEvidenceLimit
				}
				g.proofs += len(defs.Sites)
				result.Uses[access.Span] = defs
			}
			exits[i] = state
		}
		if flow.Exit >= 0 {
			result.Exit = make(map[string]DefinitionSet)
			for variable, defs := range exits[flow.Exit] {
				if variable.Scope == 0 {
					result.Exit[variable.Name] = defs
				}
			}
		} else {
			result.NoNormalExit = true
		}
		g.Index.Reaching[path] = result
	}
	return ctx.Err()
}

func (s definitionState) join(other definitionState, budget *ValueGraph) error {
	for name, defs := range s {
		if _, ok := other[name]; !ok {
			defs.MayBeUnbound = true
			s[name] = defs
		}
	}
	for name, right := range other {
		left, ok := s[name]
		if !ok {
			right.MayBeUnbound = true
			s[name] = right
			continue
		}
		left.MayBeUnbound = left.MayBeUnbound || right.MayBeUnbound
		if !slices.Equal(left.Sites, right.Sites) {
			if err := budget.charge(len(left.Sites) + len(right.Sites)); err != nil {
				return err
			}
			// The inputs are also retained at earlier reads and sibling blocks.
			sites := slices.Concat(left.Sites, right.Sites)
			slices.SortFunc(sites, func(a, b Span) int {
				if a.Start != b.Start {
					return a.Start - b.Start
				}
				return a.End - b.End
			})
			left.Sites = slices.Compact(sites)
		}
		s[name] = left
	}
	return nil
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
