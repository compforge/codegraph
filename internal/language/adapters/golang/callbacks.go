package golang

import (
	"context"

	"github.com/compforge/codegraph/internal/ir"
)

// A selector and its keyed initializer must name the same direct field.
// Receiver escapes invalidate the source even when its type is known.
type callbackResolver struct {
	ctx          context.Context
	applications map[ir.SourceLocation]application
	graph        *ir.Graph
	owners       map[ir.SourceLocation]ir.Ref
	unsafe       map[ir.SourceLocation]bool
	resolved     map[callbackRead][]ir.UseBinding
}

type callbackRead struct {
	ir.SourceLocation
	owner ir.Ref
	key   string
}

func (r *callbackResolver) dispatch(paths []string, limit int) error {
	g := r.graph
	if len(g.ParameterInputs) == 0 && len(r.owners) == 0 {
		return r.ctx.Err()
	}
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for site, call := range g.CandidateCalls(f) {
			if err := r.ctx.Err(); err != nil {
				return err
			}
			if site.Gap == "" || r.applications[ir.SourceLocation{Path: path, Span: call.Span}].blocksTarget() {
				continue
			}
			expr := f.Values.Values[call.Span]
			if expr.Op != ir.CallResult && expr.Op != ir.MethodResult {
				continue
			}
			proofs, err := r.input(path, expr)
			if err != nil {
				return err
			}
			if len(proofs) == 0 {
				continue
			}
			if err := g.BindCall(site, limit, proofs...); err != nil {
				return err
			}
			site.Gap = ""
		}
	}
	return r.ctx.Err()
}

func (r *callbackResolver) input(path string, expr ir.ValueExpr) ([]ir.UseBinding, error) {
	q := callbackRead{SourceLocation: ir.SourceLocation{Path: path, Span: expr.Input}}
	if expr.Op != ir.CallResult {
		q.key = expr.Name
		q.owner = r.owners[ir.SourceLocation{Path: path, Span: expr.Selector}]
		if q.key == "" || !q.owner.IsDeclaration() {
			return nil, nil
		}
	}
	return r.resolve(q)
}

func (r *callbackResolver) resolve(q callbackRead) ([]ir.UseBinding, error) {
	if q.End == 0 || r.unsafe[q.SourceLocation] {
		return nil, nil
	}
	if proofs, ok := r.resolved[q]; ok {
		return proofs, nil
	}
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if err := r.graph.ChargeFlow(1); err != nil {
		return nil, err
	}
	// A forwarding cycle supplies no independent value.
	r.resolved[q] = nil
	proofs, err := r.trace(q)
	r.resolved[q] = proofs
	return proofs, err
}

func (r *callbackResolver) trace(q callbackRead) ([]ir.UseBinding, error) {
	g := r.graph
	if inputs := g.ParameterInputs[q.SourceLocation]; len(inputs) > 0 {
		return r.incoming(q, inputs)
	}
	v := g.Scope.Files[q.Path].Values
	expr := v.Values[q.Span]
	if expr.Op == ir.AliasValue {
		source := q
		source.Span = expr.Input
		proofs, err := r.resolve(source)
		// Keep the written initializer as evidence when its alias names
		// a function. Forwarded arguments retain their caller's location.
		if q.key == "" && len(proofs) == 1 && proofs[0].Basis == "callable_binding" {
			proof := proofs[0]
			proof.Location = &q.SourceLocation
			return []ir.UseBinding{proof}, nil
		}
		return proofs, err
	}
	if q.key != "" {
		if expr.Op != ir.ObjectValue || r.owners[q.SourceLocation] != q.owner {
			return nil, nil
		}
		// +spec=An omitted field of a complete keyed literal is a known
		// zero value. An unknown input prevents the entire join.
		// +link=component://docs/analysis.md#跨函数值流
		field, ok := v.Literals[q.Span].Fields[q.key]
		if !ok {
			return []ir.UseBinding{}, nil
		}
		return r.resolve(callbackRead{SourceLocation: ir.SourceLocation{Path: q.Path, Span: field.Value}})
	}
	if expr.Op == ir.MemberValue {
		return r.input(q.Path, expr)
	}
	var target ir.Ref
	switch expr.Op {
	case ir.FunctionType:
		if i, ok := v.FunctionLiterals[q.Span]; ok {
			target = ir.DeclarationRef(q.Path, i)
		}
	case ir.ValueName:
		if names := g.Names[q.SourceLocation].Targets; len(names) == 1 && !g.Index.Entities[names[0].Ref].IsType() {
			target = names[0].Ref
		}
	}
	if !target.IsDeclaration() {
		return nil, nil
	}
	return []ir.UseBinding{{Target: target, Confidence: ir.Constrained, Basis: "callable_binding", Location: &q.SourceLocation}}, nil
}

// +spec=Forwarding preserves the original caller's evidence. Only a
// locally bound function acquires the current argument as its source.
// +link=component://docs/analysis.md#跨函数值流
func (r *callbackResolver) incoming(q callbackRead, inputs []ir.ArgumentBinding) ([]ir.UseBinding, error) {
	out := []ir.UseBinding{}
	for _, input := range inputs {
		// Rejected calls supply no operands. Unknown operands still
		// prevent a complete callback join.
		if r.applications[input.Site].validity == callRejected {
			continue
		}
		at := input.Operand(r.graph)
		q.SourceLocation = at
		proofs, err := r.resolve(q)
		if err != nil || proofs == nil {
			return nil, err
		}
		if err := r.graph.ChargeFlow(len(proofs)); err != nil {
			return nil, err
		}
		for _, proof := range proofs {
			if proof.Basis == "callable_binding" {
				proof.Confidence, proof.Basis, proof.Location = ir.Speculative, "callable_argument", &at
			}
			out = append(out, proof)
		}
	}
	return out, nil
}
