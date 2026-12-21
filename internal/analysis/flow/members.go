package flow

import (
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

func memberWrite(values *ir.ValueFlow, effects map[ir.Span]ir.MemberWrite, at ir.Span) (ir.MemberWrite, bool) {
	if w, ok := effects[at]; ok {
		return w, true
	}
	if values == nil {
		return ir.MemberWrite{}, false
	}
	w, ok := values.MemberWrites[at]
	w.Source = values.WriteSources[at]
	return w, ok
}

// Build the reverse index from converged inputs. A disconnected block
// must never supply a write, even if it has a syntactic edge into a join.
func indexMemberFlow(g *ir.Graph, cfg ir.ControlFlow, reachable []bool, values *ir.ValueFlow, effects map[ir.Span]ir.MemberWrite) (ir.MemberFlow, error) {
	loads := map[ir.Span]ir.FlowVariable{}
	var definitions []ir.FlowAccess
	written := map[ir.FlowVariable][]ir.MemberWrite{}
	for at, b := range cfg.Blocks {
		if !reachable[at] {
			continue
		}
		if err := g.ChargeFlow(1 + len(b.Accesses) + len(b.Successors)); err != nil {
			return ir.MemberFlow{}, err
		}
		for i, a := range b.Accesses {
			if a.Kind == ir.CallArgumentSite && effects[a.Span].Receiver.End != 0 {
				// Only the per-compilation CFG acquires a store.
				a.Kind = ir.StoreMember
				b.Accesses[i] = a
			}
			switch a.Kind {
			case ir.LoadName:
				loads[a.Span] = a.Variable
			case ir.StoreName:
				definitions = append(definitions, a)
			case ir.StoreMember:
				if w, ok := memberWrite(values, effects, a.Span); ok {
					written[a.Variable] = append(written[a.Variable], w)
				}
			}
		}
	}
	if len(written) == 0 {
		return ir.MemberFlow{}, nil
	}
	idx := ir.MemberFlow{Effects: effects, Groups: map[ir.FlowVariable]*ir.ReceiverGroup{}, Copies: map[ir.Span]ir.Span{}, Loads: map[ir.Span]ir.FlowPoint{}, Predecessors: make([][]int, len(cfg.Blocks))}
	if err := groupReceivers(g, &idx, values, definitions, loads, written); err != nil {
		return ir.MemberFlow{}, err
	}
	// Copying a captured reference into a nested local can hide a
	// mutation just as a direct write through the capture can.
	bodies := map[*ir.ReceiverGroup]int{}
	body := 0
	for at, b := range cfg.Blocks {
		if body < len(cfg.Entries) && cfg.Entries[body] == at {
			body++
		}
		if !reachable[at] {
			continue
		}
		for _, edge := range b.Successors {
			idx.Predecessors[edge.To] = append(idx.Predecessors[edge.To], at)
		}
		for i, a := range b.Accesses {
			group := idx.Groups[a.Variable]
			if group == nil {
				continue
			}
			if group.Aliased && a.Kind == ir.StoreName {
				if prior, ok := bodies[group]; ok && prior != body {
					group.Captured = true
				}
				bodies[group] = body
			}
			if a.Kind == ir.LoadName {
				idx.Loads[a.Span] = ir.FlowPoint{Block: at, Offset: i}
			}
		}
	}
	return idx, nil
}

// +spec=Walk each incoming path back to its last write to this key or
// the binding itself. A loop may revisit the starting block at its end.
// +link=component://docs/analysis.md#成员值流
func MemberSources(g *ir.Graph, at ir.ExpressionKey, name string) (*ir.MemberSources, error) {
	return memberSources(g, at, name, false)
}

// +spec=Only a unique local empty array origin can acquire element types
// from insertions. A method with the same name on another object is irrelevant.
// +link=component://docs/analysis.md#数组元素类型
func ElementSources(g *ir.Graph, at ir.ExpressionKey) ([]ir.ArrayElement, bool, error) {
	writes, err := memberSources(g, at, "", true)
	if err != nil || writes == nil {
		return nil, false, err
	}
	var items []ir.ArrayElement
	for _, site := range writes.Sites {
		elements := g.Scope.Files[at.Path].Values.MemberWrites[site].Elements
		if err := g.ChargeFlow(len(elements)); err != nil {
			return nil, false, err
		}
		items = append(items, elements...)
	}
	return items, true, nil
}

func memberSources(g *ir.Graph, at ir.ExpressionKey, name string, elements bool) (*ir.MemberSources, error) {
	defs := g.Index.Reaching[at.Path]
	idx := defs.Members
	start, ok := idx.Loads[at.Span]
	if !ok {
		return nil, nil
	}
	cfg := g.Flow[at.Path]
	values := g.Scope.Files[at.Path].Values
	root := cfg.Blocks[start.Block].Accesses[start.Offset].Variable
	// No ordering between bodies is needed if no store can touch this key.
	group := idx.Groups[root]
	if keys := group.Keys; !elements && !keys[name] && !keys[""] {
		return nil, nil
	}
	var origin ir.Span
	if elements && !group.Elements {
		return nil, nil
	}
	if group.Aliased || elements {
		var err error
		origin, err = objectOrigin(g, defs, at.Span)
		if err != nil {
			return nil, err
		}
		if elements {
			input := values.WriteSources[origin]
			if expr := values.Values[origin]; expr.Op == ir.AliasValue {
				input = expr.Input
			}
			if origin.End == 0 || values.Values[input].Op != ir.ArrayValue || len(values.Elements[input]) != 0 {
				return nil, nil
			}
		}
		if origin.End == 0 {
			return &ir.MemberSources{}, nil
		}
	}
	if group.Captured {
		return &ir.MemberSources{}, nil
	}
	result := &ir.MemberSources{Path: at.Path}
	work := []ir.FlowPoint{start}
	seen := map[int]bool{}
paths:
	for len(work) > 0 {
		last := len(work) - 1
		point := work[last]
		work = work[:last]
		b := cfg.Blocks[point.Block]
		if err := g.ChargeFlow(1 + point.Offset + len(b.UnknownWrites) + len(idx.Predecessors[point.Block])); err != nil {
			return nil, err
		}
		for i := point.Offset - 1; i >= 0; i-- {
			a := b.Accesses[i]
			if idx.Groups[a.Variable] != group {
				continue
			}
			switch a.Kind {
			case ir.StoreName:
				if group.Aliased && a.Span != origin {
					continue
				}
				result.Initial = true
				continue paths
			case ir.StoreMember:
				write, tracked := memberWrite(values, idx.Effects, a.Span)
				if !tracked || !elements && (write.Elements != nil || write.Name != "" && write.Name != name) {
					continue
				}
				if group.Aliased || elements {
					target, err := objectOrigin(g, defs, write.Receiver)
					if err != nil {
						return nil, err
					}
					if target.End == 0 {
						return &ir.MemberSources{}, nil
					}
					if target != origin {
						continue
					}
				}
				// An argument or assignment RHS can rebind this same name
				// after the receiver load but before the member store.
				if !group.Aliased && !elements {
					reads, stores := defs.Uses[at.Span], defs.Uses[write.Receiver]
					if len(reads.Sites) == 1 && len(stores.Sites) == 1 && reads.Sites[0] != stores.Sites[0] {
						continue
					}
				}
				if elements {
					// Unlike replacement, insertion keeps all prior elements.
					if len(write.Elements) == 0 {
						return &ir.MemberSources{}, nil
					}
					result.Sites = append(result.Sites, a.Span)
					continue
				}
				if write.Source.End == 0 {
					return &ir.MemberSources{}, nil
				}
				result.Sites = append(result.Sites, write.Source)
				continue paths
			case ir.DeleteName:
				return &ir.MemberSources{}, nil
			}
		}
		if b.Barrier == ir.InvalidateAll || slices.ContainsFunc(b.UnknownWrites, func(v ir.FlowVariable) bool { return idx.Groups[v] == group }) {
			return &ir.MemberSources{}, nil
		}
		// Reaching a separate body's entry without a binding gives no
		// ordering between its read and writes in the enclosing body.
		if len(idx.Predecessors[point.Block]) == 0 {
			return &ir.MemberSources{}, nil
		}
		for _, prev := range idx.Predecessors[point.Block] {
			if !seen[prev] {
				seen[prev] = true
				work = append(work, ir.FlowPoint{Block: prev, Offset: len(cfg.Blocks[prev].Accesses)})
			}
		}
	}
	if len(result.Sites) == 0 {
		return nil, nil
	}
	slices.SortFunc(result.Sites, func(a, b ir.Span) int { return a.Start - b.Start })
	result.Sites = slices.Compact(result.Sites)
	return result, nil
}
