package checkedcall

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/flow"
	"github.com/compforge/codegraph/internal/ir"
)

// A selector and its keyed initializer must name the same direct field.
// Receiver escapes invalidate the source even when its type is known.
type callbackSources struct {
	ctx    context.Context
	graph  *ir.Graph
	owners map[ir.SourceLocation]ir.Ref
	unsafe map[ir.SourceLocation]bool
}

type callbackRead struct {
	ir.SourceLocation
	owner ir.Ref
	key   string
}

func (r *callbackSources) dispatch(paths []string, limit int) error {
	g := r.graph
	if len(g.Resolution.ParameterInputs) == 0 && len(r.owners) == 0 {
		return r.ctx.Err()
	}
	solver := flow.NewCallbackSolver(r.ctx, g, flow.CallbackRules[callbackRead]{
		Admit: func(q callbackRead) bool { return q.End != 0 && !r.unsafe[q.SourceLocation] },
		Read:  r.read,
		Argument: func(q callbackRead, at ir.SourceLocation) callbackRead {
			q.SourceLocation = at
			return q
		},
		Rejected: func(at ir.SourceLocation) bool { return g.Resolution.Inputs.Checked.Applications[at].Rejected },
	})
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for site, call := range g.CandidateCalls(f) {
			if err := r.ctx.Err(); err != nil {
				return err
			}
			if site.Gap == "" || g.Resolution.Inputs.Checked.Applications[ir.SourceLocation{Path: path, Span: call.Span}].Disallowed {
				continue
			}
			expr := f.Values.Values[call.Span]
			if expr.Op != ir.CallResult && expr.Op != ir.MethodResult {
				continue
			}
			candidates, err := solver.Resolve(r.input(path, expr))
			if err != nil {
				return err
			}
			if len(candidates) == 0 {
				continue
			}
			// Check the budget for the entire cached result before
			// materializing any proof or changing the call.
			if len(candidates) > g.Remaining(limit) {
				return ir.ErrEvidenceLimit
			}
			for _, candidate := range candidates {
				if err := g.BindCall(site, limit, candidate.Binding()); err != nil {
					return err
				}
			}
			site.Gap = ""
		}
	}
	return r.ctx.Err()
}

func (r *callbackSources) input(path string, expr ir.ValueExpr) callbackRead {
	q := callbackRead{SourceLocation: ir.SourceLocation{Path: path, Span: expr.Input}}
	if expr.Op != ir.CallResult {
		q.key = expr.Name
		q.owner = r.owners[ir.SourceLocation{Path: path, Span: expr.Selector}]
		if q.key == "" || !q.owner.IsDeclaration() {
			return callbackRead{}
		}
	}
	return q
}

type callbackSource = ir.CallbackSource[callbackRead]

func (r *callbackSources) read(q callbackRead) (callbackSource, error) {
	g := r.graph
	if inputs := g.Resolution.ParameterInputs[q.SourceLocation]; len(inputs) > 0 {
		return callbackSource{Kind: ir.CallbackArguments, Arguments: inputs}, nil
	}
	v := g.Scope.Files[q.Path].Values
	expr := v.Values[q.Span]
	if expr.Op == ir.AliasValue {
		source := q
		source.Span = expr.Input
		if q.key == "" {
			return callbackSource{Kind: ir.CallbackAlias, At: q.SourceLocation, Next: source}, nil
		}
		return callbackSource{Kind: ir.CallbackForward, Next: source}, nil
	}
	if q.key != "" {
		if expr.Op != ir.ObjectValue || r.owners[q.SourceLocation] != q.owner {
			return callbackSource{}, nil
		}
		// +spec=An omitted field of a complete keyed literal is a known
		// zero value. An unknown input prevents the entire join.
		// +link=component://docs/compiler/analysis.md#跨函数值流
		field, ok := v.Literals[q.Span].Fields[q.key]
		if !ok {
			return callbackSource{Kind: ir.CallbackEmpty}, nil
		}
		return callbackSource{Kind: ir.CallbackForward, Next: callbackRead{SourceLocation: ir.SourceLocation{Path: q.Path, Span: field.Value}}}, nil
	}
	if expr.Op == ir.MemberValue {
		return callbackSource{Kind: ir.CallbackForward, Next: r.input(q.Path, expr)}, nil
	}
	var target ir.Ref
	switch expr.Op {
	case ir.FunctionType:
		if i, ok := v.FunctionLiterals[q.Span]; ok {
			target = ir.DeclarationRef(q.Path, i)
		}
	case ir.ValueName:
		if names := g.Resolution.Names[q.SourceLocation].Targets; len(names) == 1 && !g.Index.Entities[names[0].Ref].IsType() {
			target = names[0].Ref
		}
	}
	if !target.IsDeclaration() {
		return callbackSource{}, nil
	}
	return callbackSource{Kind: ir.CallbackBinding, Target: target, At: q.SourceLocation}, nil
}
