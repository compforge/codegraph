package semantic

import (
	"context"
	"maps"
)

// NarrowTypes propagates branch-local types over an acyclic control-flow graph.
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
		exits := make([]typeEnvironment, len(flow.Blocks))
		for i, block := range flow.Blocks {
			if err := ctx.Err(); err != nil {
				return err
			}
			var state typeEnvironment
			for j, edge := range block.Incoming {
				if block.Opaque {
					break
				}
				in := exits[edge.From]
				if err := g.Values.charge(len(in)); err != nil {
					return err
				}
				next := maps.Clone(in)
				if guard := edge.Guard; guard != nil {
					next = next.refine(guard.Variable, g.Values.Read(ExpressionKey{Path: path, Span: guard.Class}))
				}
				if j == 0 {
					state = next
				} else {
					state.intersect(next)
				}
			}
			for _, a := range block.Accesses {
				if a.Kind != LoadName {
					delete(state, a.Variable)
					continue
				}
				if t, ok := state[a.Variable]; ok {
					if err := g.narrow(path, a.Span, t, limit); err != nil {
						return err
					}
				}
			}
			exits[i] = state
		}
	}
	return ctx.Err()
}

// Names belong to one execution scope. Nested scopes start at independent entries.
type typeEnvironment map[FlowVariable]Type

func (env typeEnvironment) refine(name FlowVariable, types TypeSet) typeEnvironment {
	if len(types) != 1 || len(types[0].Layers) != 1 || types[0].Layers[0] != ClassValueLayer {
		return env
	}
	if env == nil {
		env = make(typeEnvironment)
	}
	instance := types[0]
	instance.Layers = nil
	instance.Confidence = instance.Confidence.Weaker(Constrained)
	env[name] = instance
	return env
}

func (env typeEnvironment) intersect(other typeEnvironment) {
	for name, t := range env {
		u, ok := other[name]
		if !ok || !t.SameType(u) {
			delete(env, name)
			continue
		}
		t.Confidence = t.Confidence.Weaker(u.Confidence)
		env[name] = t
	}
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

// narrow records a proof at one expression, never on the declaration.
// +link=component://docs/compiler.md
func (g *Graph) narrow(path string, site Span, typ Type, limit int) error {
	if g.Remaining(limit) < 1 {
		return ErrEvidenceLimit
	}
	if g.Narrowed[path] == nil {
		g.Narrowed[path] = make(map[Span]Type)
	}
	g.Narrowed[path][site] = typ
	g.proofs++
	return nil
}
