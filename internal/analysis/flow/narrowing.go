package flow

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// NarrowTypes propagates branch-local types over reachable control-flow edges.
// +spec=A proof survives a join only if every continuing predecessor supplies the same type.
// +why=A return or raise has no successor at the join. A write invalidates the previous proof.
// +link=component://docs/compiler.md
// +case=component://tests/semantics/python_narrowing_test.go
func NarrowTypes(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	for _, path := range paths {
		flow := g.Flow[path]
		if !flow.HasGuards() {
			continue
		}
		inputs, err := solveForward(ctx, g, flow, forwardAnalysis[typeEnvironment]{
			transfer: func(s typeEnvironment, b ir.BasicBlock) { s.apply(b, nil) },
			guard: func(s typeEnvironment, guard *ir.TypeGuard) {
				if guard.Test.Member != "" {
					s.constrain(guard.Variable, guard.Test)
				} else {
					s.refine(guard.Variable, g.Values.Read(ir.ExpressionKey{Path: path, Span: guard.Class}))
				}
			},
			join: typeEnvironment.intersect,
		})
		if err != nil {
			return err
		}
		proofs := make(map[ir.Span]ir.Narrowing)
		for at, state := range inputs {
			if state == nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			state.apply(flow.Blocks[at], proofs)
			if len(proofs) > g.Remaining(limit) {
				return ir.ErrEvidenceLimit
			}
		}
		g.RecordNarrowing(path, proofs)
	}
	return ctx.Err()
}

type typeEnvironment map[ir.FlowVariable]ir.Narrowing

func (env typeEnvironment) constrain(name ir.FlowVariable, test ir.Discriminant) {
	n := env[name]
	if !slices.Contains(n.Tests, test) {
		n.Tests = append(slices.Clip(n.Tests), test)
		env[name] = n
	}
}

func (env typeEnvironment) apply(block ir.BasicBlock, proofs map[ir.Span]ir.Narrowing) {
	if block.Barrier != ir.NoBarrier {
		clear(env)
	}
	for _, a := range block.Accesses {
		switch a.Kind {
		case ir.LoadName:
			if t, ok := env[a.Variable]; ok && proofs != nil {
				proofs[a.Span] = t
			}
		case ir.StoreMember:
			if n := env[a.Variable]; n.Instance.Known() {
				env[a.Variable] = ir.Narrowing{Instance: n.Instance}
			} else {
				delete(env, a.Variable)
			}
		default:
			delete(env, a.Variable)
		}
	}
}

func (env typeEnvironment) refine(name ir.FlowVariable, types ir.TypeSet) {
	if len(types) != 1 || len(types[0].Layers) != 1 || types[0].Layers[0] != ir.ClassValueLayer {
		return
	}
	instance := types[0]
	instance.Layers = nil
	instance.Confidence = instance.Confidence.Weaker(ir.Constrained)
	env[name] = ir.Narrowing{Instance: instance}
}

func (env typeEnvironment) intersect(other typeEnvironment, g *ir.Graph) (bool, error) {
	changed := false
	for name, current := range env {
		incoming, ok := other[name]
		if !ok {
			delete(env, name)
			changed = true
			continue
		}
		var common ir.Narrowing
		if current.Instance.Known() && current.Instance.SameType(incoming.Instance) {
			common.Instance = current.Instance
			common.Instance.Confidence = current.Instance.Confidence.Weaker(incoming.Instance.Confidence)
		}
		for _, test := range current.Tests {
			if err := g.ChargeFlow(len(incoming.Tests)); err != nil {
				return false, err
			}
			if slices.Contains(incoming.Tests, test) {
				common.Tests = append(common.Tests, test)
			}
		}
		if len(common.Tests) != len(current.Tests) || common.Instance.Confidence != current.Instance.Confidence {
			changed = true
			if len(common.Tests) == 0 && !common.Instance.Known() {
				delete(env, name)
			} else {
				env[name] = common
			}
		}
	}
	return changed, nil
}
