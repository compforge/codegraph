package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/analysis/binding"
	"github.com/compforge/codegraph/internal/ir"
)

func (c *checker) calls(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	ns := &NamespaceIndex{Index: g.Index, names: g.Names}
	return binding.ResolveCalls(ctx, g, paths, limit, binding.CallRules{
		Lookup: func(q ir.CallOperand) (ir.DirectCall, error) {
			if c.applications[q.Location()].blocksTarget() {
				return ir.DirectCall{Lookup: ir.CallDisallowed}, nil
			}
			// A local variable may be assigned both a method value and a function.
			if q.Blocked {
				return ir.DirectCall{Lookup: ir.CallableAlternatives}, nil
			}
			return ir.DirectCall{Lookup: ir.CallableFallback}, nil
		},
		Hints: func(q ir.CallOperand, hints *binding.CallHints) error {
			return methodHints(ctx, g, ns, q, hints)
		},
		Callable: func(q ir.CallOperand) (ir.CallableBinding, error) {
			return g.Callables[q.CalleeLocation()], nil
		},
		Unbound: c.unboundCallee,
	})
}

// +spec=Only go/types can confirm a builtin call. A declaration in
// another file can shadow a predeclared name after extraction.
// +link=component://docs/languages.md#引用与类型线索
func (c *checker) unboundCallee(q ir.CallOperand) ir.UnboundCallee {
	if q.Blocked {
		return ir.DynamicCallee
	}
	fun := c.applications[q.Location()].fun
	if fun.IsBuiltin() {
		return ir.BuiltinCallee
	}
	if q.Builtin && !validType(fun.Type) {
		return ir.PossibleBuiltin
	}
	return ir.UnknownCallee
}
