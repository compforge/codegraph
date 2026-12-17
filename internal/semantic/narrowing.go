package semantic

import "context"

// NarrowTypes propagates branch-local types over reachable control-flow edges.
// +spec=A proof survives a join only if every continuing predecessor supplies the same type.
// +why=A return or raise has no successor at the join. A write invalidates the previous proof.
// +link=component://docs/compiler.md
// +case=component://tests/semantics/python_narrowing_test.go
func NarrowTypes(ctx context.Context, g *Graph, paths []string, limit int) error {
	for _, path := range paths {
		flow := g.Flow[path]
		if len(flow.Operands) == 0 {
			continue
		}
		inputs, err := solveForward(ctx, g, flow, forwardAnalysis[typeEnvironment]{
			transfer: func(s typeEnvironment, b BasicBlock) { s.apply(b, nil) },
			guard: func(s typeEnvironment, guard *TypeGuard) {
				s.refine(guard.Variable, g.Values.Read(ExpressionKey{Path: path, Span: guard.Class}))
			},
			join: typeEnvironment.intersect,
		})
		if err != nil {
			return err
		}
		proofs := make(map[Span]Type)
		for at, state := range inputs {
			if state == nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			state.apply(flow.Blocks[at], proofs)
			if len(proofs) > g.Remaining(limit) {
				return ErrEvidenceLimit
			}
		}
		g.proofs += len(proofs)
		g.Narrowed[path] = proofs
	}
	return ctx.Err()
}

type typeEnvironment map[FlowVariable]Type

func (env typeEnvironment) apply(block BasicBlock, proofs map[Span]Type) {
	if block.Barrier != NoBarrier {
		clear(env)
	}
	for _, a := range block.Accesses {
		if a.Kind != LoadName {
			delete(env, a.Variable)
		} else if t, ok := env[a.Variable]; ok && proofs != nil {
			proofs[a.Span] = t
		}
	}
}

func (env typeEnvironment) refine(name FlowVariable, types TypeSet) {
	if len(types) != 1 || len(types[0].Layers) != 1 || types[0].Layers[0] != ClassValueLayer {
		return
	}
	instance := types[0]
	instance.Layers = nil
	instance.Confidence = instance.Confidence.Weaker(Constrained)
	env[name] = instance
}

func (env typeEnvironment) intersect(other typeEnvironment, _ *Graph) (bool, error) {
	changed := false
	for name, t := range env {
		u, ok := other[name]
		if !ok || !t.SameType(u) {
			delete(env, name)
			changed = true
		} else if weaker := t.Confidence.Weaker(u.Confidence); weaker != t.Confidence {
			t.Confidence = weaker
			env[name] = t
			changed = true
		}
	}
	return changed, nil
}

// TypeAt selects the proof at one source use, leaving the inferred value intact.
func (g *Graph) TypeAt(path string, span Span) (Type, bool) {
	if t, ok := g.Narrowed[path][span]; ok {
		return t, true
	}
	types := g.Values.Read(ExpressionKey{Path: path, Span: span})
	if len(types) != 1 {
		return Type{}, false
	}
	return types[0], true
}
