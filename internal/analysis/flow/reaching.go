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
		exposed, err := exposedReads(g, flow)
		if err != nil {
			return err
		}
		inputs, err := solveForward(ctx, g, flow, forwardAnalysis[definitionState]{
			transfer: func(s definitionState, b ir.BasicBlock) { s.apply(b, exposed, nil) },
			join:     definitionState.join,
		})
		if err != nil {
			return err
		}
		result := ir.ReachingDefinitions{Uses: make(map[ir.Span]ir.DefinitionSet)}
		values := g.Scope.Files[path].Values
		if values != nil && (len(values.MemberWrites) > 0 || len(values.CallArguments) > 0) {
			result.Reachable = make([]bool, len(inputs))
			for i, state := range inputs {
				result.Reachable[i] = state != nil
			}
		}
		remaining := g.Remaining(limit)
		proofs := 0
		var captures []capture
		for at, state := range inputs {
			if state == nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			state.apply(flow.Blocks[at], nil, func(offset int, a ir.FlowAccess, defs ir.DefinitionSet) {
				if a.Kind == ir.CaptureName {
					captures = append(captures, capture{ir.FlowPoint{Block: at, Offset: offset}, a, defs})
				} else {
					result.Uses[a.Span] = defs
				}
			})
			if at == flow.Exit {
				result.Exit = make(map[string]ir.DefinitionSet)
				for variable, defs := range state {
					if variable.Scope == 0 {
						result.Exit[variable.Name] = defs
					}
				}
			}
		}
		if err := resolveCaptures(ctx, g, path, flow, captures, &result); err != nil {
			return err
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

// +spec=Only upward-exposed reads need incoming definitions. A load or
// capture before the first local store can consume a predecessor's value,
// including a loop back edge. Module bindings also feed the exit index.
// +link=component://docs/analysis.md#到达定义
func exposedReads(g *ir.Graph, flow ir.ControlFlow) (map[ir.FlowVariable]bool, error) {
	exposed := make(map[ir.FlowVariable]bool)
	written := make(map[ir.FlowVariable]int)
	for i, b := range flow.Blocks {
		if err := g.ChargeFlow(1 + len(b.Accesses)); err != nil {
			return nil, err
		}
		for _, a := range b.Accesses {
			if a.Variable.Scope == 0 {
				continue
			}
			switch a.Kind {
			case ir.StoreName, ir.DeleteName:
				written[a.Variable] = i + 1
			case ir.LoadName, ir.CaptureName:
				if written[a.Variable] != i+1 {
					exposed[a.Variable] = true
				}
			}
		}
	}
	return exposed, nil
}

func (s definitionState) apply(block ir.BasicBlock, exposed map[ir.FlowVariable]bool, record func(int, ir.FlowAccess, ir.DefinitionSet)) {
	if block.Barrier == ir.InvalidateAll {
		clear(s)
	}
	for _, name := range block.UnknownWrites {
		s[name] = ir.DefinitionSet{MayBeUnbound: true}
	}
	for offset, a := range block.Accesses {
		// Replay every access when materializing the final per-site facts.
		if exposed != nil && a.Variable.Scope != 0 && !exposed[a.Variable] {
			continue
		}
		switch a.Kind {
		case ir.StoreName:
			s[a.Variable] = ir.DefinitionSet{Sites: []ir.Span{a.Span}}
		case ir.DeleteName:
			s[a.Variable] = ir.DefinitionSet{MayBeUnbound: true}
		case ir.CaptureName, ir.LoadName:
			if record != nil {
				defs, ok := s[a.Variable]
				if !ok {
					defs.MayBeUnbound = true
				}
				record(offset, a, defs)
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
		// Block inputs share immutable site lists. The edge traversal
		// already charged for this entry. Only scan distinct lists.
		shared := len(left.Sites) == len(right.Sites) && len(left.Sites) > 0 && &left.Sites[0] == &right.Sites[0]
		if len(right.Sites) > 0 && !shared {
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
