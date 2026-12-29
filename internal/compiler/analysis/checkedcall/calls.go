// Package checkedcall resolves calls from checked applications, selector sites
// and function values. It uses only detached semantic facts.
package checkedcall

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/binding"
	"github.com/compforge/codegraph/internal/ir"
)

func Resolve(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	return binding.ResolveCalls(ctx, g, paths, limit, binding.CallRules{
		Lookup: func(q ir.CallOperand) (ir.DirectCall, error) {
			if g.Resolution.Inputs.Checked.Applications[q.Location()].Disallowed {
				return ir.DirectCall{Lookup: ir.CallDisallowed}, nil
			}
			// A local variable may be assigned both a method value and a function.
			if q.Blocked {
				return ir.DirectCall{Lookup: ir.CallableAlternatives}, nil
			}
			return ir.DirectCall{Lookup: ir.CallableFallback}, nil
		},
		Hints: func(q ir.CallOperand, hints *binding.CallHints) error {
			return methodHints(ctx, g, q, hints)
		},
		Callable: func(q ir.CallOperand) (ir.CallableBinding, error) {
			return g.Resolution.Callables[q.CalleeLocation()], nil
		},
		Unbound: func(q ir.CallOperand) ir.UnboundCallee {
			return unboundCallee(q, g.Resolution.Inputs.Checked.Applications[q.Location()])
		},
	})
}

// +spec=Only go/types can confirm a builtin call. A declaration in
// another file can shadow a predeclared name after extraction.
// +link=component://docs/frontend/go.md#引用与类型线索
func unboundCallee(q ir.CallOperand, app ir.CheckedApplication) ir.UnboundCallee {
	switch {
	case q.Blocked:
		return ir.DynamicCallee
	case app.Builtin:
		return ir.BuiltinCallee
	case q.Builtin && app.UnknownType:
		return ir.PossibleBuiltin
	default:
		return ir.UnknownCallee
	}
}

func methodHints(ctx context.Context, g *ir.Graph, call ir.CallOperand, hints *binding.CallHints) error {
	files := g.Scope.Files
	var fallback []string
	for _, selector := range g.Resolution.Inputs.Checked.Applications[call.Location()].Selectors {
		if err := ctx.Err(); err != nil {
			return err
		}
		selection := g.Selections[ir.SourceLocation{Path: call.Path, Span: selector.At}]
		// A failed selection on a typed operand excludes namesakes.
		if selector.Fallback != "" && len(selection.Members) == 0 && !selection.Known {
			fallback = append(fallback, selector.Fallback)
		}
		// A selector outside the callee supplied a stored function value.
		// The call names the local binding, even if it shares the method name.
		// +link=component://docs/compiler/pipeline.md#调用解析的证据
		basis := "receiver_type"
		if selector.At != call.NameSpan {
			basis = "callable_binding"
		}
		for _, m := range selection.Members {
			if files[m.Path].Declarations[m.Declaration].Kind != "method" {
				continue
			}
			if err := hints.Add(m, basis, ir.Constrained); err != nil {
				return err
			}
		}
	}
	scope, ok := g.Resolution.Inputs.Checked.MethodScopes[call.Path]
	if !ok {
		return nil
	}
	for _, method := range fallback {
		for _, name := range g.Resolution.Inputs.Checked.ScopeFiles[scope] {
			if err := ctx.Err(); err != nil {
				return err
			}
			for i, d := range files[name].Declarations {
				if d.Name != method || d.Kind != "method" {
					continue
				}
				target := ir.MethodTarget{BindingTarget: ir.BindingTarget{Ref: ir.SourceRef(name, i), Confidence: ir.Speculative}}
				if err := hints.Add(target, "method_name", ir.Speculative); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
