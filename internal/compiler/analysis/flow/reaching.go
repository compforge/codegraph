package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/compiler/ir"
)

type definitionState map[ir.FlowVariable]ir.DefinitionSet

// +spec=A store replaces all earlier definitions of the name. At a join take
// the union of definitions from continuing paths, including absent values.
// +link=component://docs/compiler/README.md
// +case=component://tests/semantics/python_import_bindings_test.go
func FindReachingDefinitions(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		if _, ready := g.Index.Reaching[path]; ready {
			continue
		}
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
		remaining := g.Remaining(limit)
		proofs := 0
		for at, state := range inputs {
			if state == nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			state.apply(flow.Blocks[at], nil, func(a ir.FlowAccess, defs ir.DefinitionSet) {
				if a.Snapshot {
					if result.Snapshots == nil {
						result.Snapshots = make(map[ir.FlowAccess]ir.DefinitionSet)
					}
					result.Snapshots[a] = defs
				} else {
					result.Uses[a.Span] = defs
				}
			})
			if at == flow.Exit {
				result.Exit = make(map[string]ir.DefinitionSet)
				for variable, defs := range state {
					if variable.Scope == 0 && variable.Receiver.End == 0 {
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
		for _, defs := range result.Snapshots {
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

// +spec=Only upward-exposed reads need incoming definitions. A load
// before the first local store can consume a predecessor's value,
// including a loop back edge. Module bindings also feed the exit index.
// +link=component://docs/compiler/analysis.md#到达定义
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
			case ir.LoadName:
				if written[a.Variable] != i+1 {
					exposed[a.Variable] = true
				}
			}
		}
	}
	return exposed, nil
}

func (s definitionState) apply(block ir.BasicBlock, exposed map[ir.FlowVariable]bool, record func(ir.FlowAccess, ir.DefinitionSet)) {
	if block.Barrier == ir.InvalidateAll {
		clear(s)
	}
	for _, name := range block.UnknownWrites {
		s[name] = ir.DefinitionSet{MayBeUnbound: true}
	}
	for _, a := range block.Accesses {
		// Replay every access when materializing the final per-site facts.
		if exposed != nil && a.Variable.Scope != 0 && !exposed[a.Variable] {
			continue
		}
		switch a.Kind {
		case ir.StoreName:
			s[a.Variable] = ir.DefinitionSet{Sites: []ir.Span{a.Span}}
		case ir.DeleteName:
			s[a.Variable] = ir.DefinitionSet{MayBeUnbound: true}
		case ir.LoadName:
			if record != nil {
				defs, ok := s[a.Variable]
				if !ok {
					defs.MayBeUnbound = true
				}
				record(a, defs)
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
