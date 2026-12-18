package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

type definitionState map[ir.FlowVariable]ir.DefinitionSet

// +spec=A store replaces all earlier definitions of the name. At a join take
// the union of definitions from continuing paths, including absent values.
// +link=component://docs/compiler.md
// +case=component://tests/semantics/python_import_bindings_test.go
func FindReachingDefinitions(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		flow := g.Flow[path]
		if len(flow.Blocks) == 0 {
			continue
		}
		inputs, err := solveForward(ctx, g, flow, forwardAnalysis[definitionState]{
			transfer: func(s definitionState, b ir.BasicBlock) { s.apply(b, nil) },
			join:     definitionState.join,
		})
		if err != nil {
			return err
		}
		result := ir.ReachingDefinitions{Uses: make(map[ir.Span]ir.DefinitionSet)}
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
				result.Exit = make(map[string]ir.DefinitionSet)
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
				return ir.ErrEvidenceLimit
			}
		}
		result.NoNormalExit = result.Exit == nil
		g.RecordReaching(path, result, proofs)
	}
	return ctx.Err()
}

func (s definitionState) apply(block ir.BasicBlock, uses map[ir.Span]ir.DefinitionSet) {
	if block.Barrier == ir.InvalidateAll {
		clear(s)
	}
	for _, name := range block.UnknownWrites {
		s[name] = ir.DefinitionSet{MayBeUnbound: true}
	}
	for _, a := range block.Accesses {
		switch a.Kind {
		case ir.StoreName:
			s[a.Variable] = ir.DefinitionSet{Sites: []ir.Span{a.Span}}
		case ir.DeleteName:
			s[a.Variable] = ir.DefinitionSet{MayBeUnbound: true}
		case ir.LoadName:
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

func (s definitionState) join(other definitionState, g *ir.Graph) (bool, error) {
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
			if err := g.ChargeFlow(len(left.Sites) + len(right.Sites)); err != nil {
				return false, err
			}
			if !slices.Equal(left.Sites, right.Sites) {
				// Other blocks can still share either input slice.
				sites := slices.Concat(left.Sites, right.Sites)
				slices.SortFunc(sites, func(a, b ir.Span) int {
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
