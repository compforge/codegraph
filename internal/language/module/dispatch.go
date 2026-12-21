package module

import (
	"context"
	"slices"

	"github.com/compforge/codegraph/internal/analysis/flow"
	"github.com/compforge/codegraph/internal/analysis/types"
	"github.com/compforge/codegraph/internal/ir"
)

// Dispatch follows value inputs only after every participating language
// has recorded its calls. It never changes the callee's shared signature.
func Dispatch(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	return StructFields{}.Dispatch(ctx, g, paths, limit)
}

// StructFields identifies direct field selectors and complete keyed
// initializers by their declaring type. A type alone is not a value source.
type StructFields struct {
	Owners map[ir.SourceLocation]ir.Ref
	Unsafe map[ir.SourceLocation]bool
}

func (fields StructFields) Dispatch(ctx context.Context, g *ir.Graph, paths []string, limit int) error {
	if len(g.ParameterInputs) == 0 && len(g.ResultBindings) == 0 && len(fields.Owners) == 0 {
		return ctx.Err()
	}
	r := dispatchResolver{
		fields:           fields,
		callableResolver: callableResolver{ctx: ctx, graph: g, cache: make(map[ir.SourceLocation]ir.CallableBinding), selections: g.Selections},
		resolved:         make(map[valueRead][]dispatchProof),
	}
	for _, path := range paths {
		f := g.Scope.Files[path]
		if f.Values == nil {
			continue
		}
		for site, call := range g.CandidateCalls(f) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if site.Gap == "" {
				continue
			}
			expr := f.Values.Values[call.Span]
			q := valueRead{SourceLocation: ir.SourceLocation{Path: path, Span: expr.Input}}
			if expr.Op == ir.MethodResult && expr.Name != "" {
				if !q.selectField(expr, fields) {
					continue
				}
			} else if expr.Op != ir.CallResult {
				continue
			}
			proofs, err := r.resolve(q)
			if err != nil {
				return err
			}
			if len(proofs) == 0 {
				continue
			}
			if err := r.bind(site, q.key, proofs, limit); err != nil {
				return err
			}
			site.Gap = ""
		}
	}
	return ctx.Err()
}

type dispatchProof struct {
	ir.UseBinding
	// member is set only when this direct field owns the callable body.
	member bool
}

func (r *dispatchResolver) bind(site *ir.CallSite, key string, proofs []dispatchProof, limit int) error {
	calls := make([]ir.UseBinding, 0, len(proofs))
	var members []bindingTarget
	for _, p := range proofs {
		calls = append(calls, p.UseBinding)
		if key != "" && p.member {
			members = append(members, bindingTarget{Ref: p.Target, Confidence: p.Confidence})
		}
	}
	if len(members) == len(proofs) {
		if err := r.graph.BindCallee(site, uniqueBindingTargets(members), limit); err != nil {
			return err
		}
	}
	return r.graph.BindCall(site, limit, calls...)
}

// Each result is evaluated against its own application. Popping the
// frame when reading an argument restores the caller's environment.
type application struct {
	site   ir.SourceLocation
	target ir.Ref
	slots  map[ir.Span]int
	parent *application
}

type valueRead struct {
	frame *application
	ir.SourceLocation
	key   string
	owner ir.Ref
}

func (q *valueRead) selectField(expr ir.ValueExpr, fields StructFields) bool {
	q.key = expr.Name
	if fields.Owners == nil {
		return true
	}
	q.owner = fields.Owners[ir.SourceLocation{Path: q.Path, Span: expr.Selector}]
	return q.owner.IsDeclaration()
}

type dispatchResolver struct {
	fields StructFields
	callableResolver
	resolved map[valueRead][]dispatchProof
}

// A use may reach the parameter through copies, including a copied
// property. A new assignment breaks that path. Keep each field separate.
func (r *dispatchResolver) resolve(q valueRead) ([]dispatchProof, error) {
	if q.End == 0 || r.fields.Unsafe[q.SourceLocation] {
		return nil, nil
	}
	if result, ok := r.resolved[q]; ok {
		return result, nil
	}
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if err := r.graph.ChargeFlow(1); err != nil {
		return nil, err
	}
	// A forwarding cycle supplies no independent value.
	r.resolved[q] = nil
	result, err := r.trace(q)
	r.resolved[q] = result
	return result, err
}

func (r *dispatchResolver) trace(q valueRead) ([]dispatchProof, error) {
	g := r.graph
	v := g.Scope.Files[q.Path].Values
	if frame := q.frame; frame != nil {
		if slot, ok := frame.slots[q.Span]; ok {
			input := ir.ArgumentBinding{Site: frame.site, Callee: frame.target, Slot: slot}
			return r.value(valueRead{SourceLocation: input.Operand(g), key: q.key, frame: frame.parent})
		}
	} else if inputs := g.ParameterInputs[q.SourceLocation]; len(inputs) > 0 {
		return r.incoming(inputs, q)
	}
	expr := v.Values[q.Span]
	switch expr.Op {
	case ir.CallResult, ir.MethodResult:
		return r.returned(q)
	case ir.ChoiceValue:
		if q.frame == nil {
			return nil, nil
		}
		return r.alternatives(q, []ir.Span{expr.Input, expr.Alternative})
	case ir.ObjectValue:
		// A direct field may itself contain a parameter of this factory.
		obj := v.Literals[q.Span]
		field, ok := obj.Fields[q.key]
		if q.owner.IsDeclaration() {
			if r.fields.Owners[q.SourceLocation] != q.owner {
				return nil, nil
			}
			// +spec=An omitted direct field of a complete struct literal
			// contributes no target. Unknown inputs still block the join.
			// +link=component://docs/analysis.md#跨函数值流
			if !ok {
				return []dispatchProof{}, nil
			}
			fieldAt := ir.SourceLocation{Path: q.Path, Span: field.Value}
			return r.prove(valueRead{SourceLocation: fieldAt}, ir.Constrained, "callable_binding")
		}
		if q.frame == nil || !ok || obj.Filter != nil || field.Value.End == 0 || field.AfterSpreads != len(obj.Spreads) {
			return nil, nil
		}
		q.Span, q.key = field.Value, ""
		proofs, err := r.value(q)
		proofs = slices.Clone(proofs)
		// The field merely stores this value. Its declaration is independent.
		for i := range proofs {
			proofs[i].member = false
		}
		return proofs, err
	case ir.MemberValue:
		if q.key != "" || expr.Name == "" || !q.selectField(expr, r.fields) {
			return nil, nil
		}
		q.Span = expr.Input
		return r.resolve(q)
	case ir.AliasValue:
		if expr.Nullable {
			return nil, nil
		}
		q.Span = expr.Input
		return r.resolve(q)
	case ir.ValueName:
		defs := g.Index.Reaching[q.Path].Uses[q.Span]
		if defs.MayBeUnbound || len(defs.Sites) != 1 {
			return nil, nil
		}
		if q.key != "" {
			writes, err := flow.MemberSources(g, ir.ExpressionKey{Path: q.Path, Span: q.Span}, q.key)
			if err != nil || writes != nil {
				return nil, err
			}
		}
		q.Span = defs.Sites[0]
		if source, ok := v.WriteSources[q.Span]; ok {
			q.Span = source
		}
		return r.resolve(q)
	}
	return nil, nil
}

// +spec=Publish candidates only when every incoming argument contributes
// evidence. The argument location belongs to the caller, the call to the body.
// +link=component://docs/analysis.md#跨函数值流
func (r *dispatchResolver) incoming(inputs []ir.ArgumentBinding, q valueRead) ([]dispatchProof, error) {
	// A non-nil empty slice represents proven absence, including through
	// forwarding. A nil slice means the source is not known.
	out := []dispatchProof{}
	for _, b := range inputs {
		at := b.Operand(r.graph)
		if at.End == 0 {
			return nil, nil
		}
		q.SourceLocation = at
		proofs, err := r.value(q)
		if err != nil || proofs == nil {
			return nil, err
		}
		if err := r.graph.ChargeFlow(len(proofs)); err != nil {
			return nil, err
		}
		for _, proof := range proofs {
			// A local field initializer is direct evidence only until the
			// value crosses a call boundary. Keep earlier argument evidence
			// intact when a forwarding parameter supplied the field.
			if proof.Basis == "callable_binding" {
				proof.Confidence, proof.Basis, proof.Location = ir.Speculative, "callable_argument", &at
			}
			out = append(out, proof)
		}
	}
	return out, nil
}

// Prefer a concrete function already known at this expression. A
// symbolic operand may need a parameter or another return substitution.
func (r *dispatchResolver) value(q valueRead) ([]dispatchProof, error) {
	return r.prove(q, ir.Speculative, "callable_argument")
}

func (r *dispatchResolver) prove(q valueRead, confidence ir.Confidence, basis string) ([]dispatchProof, error) {
	if q.End == 0 {
		return nil, nil
	}
	if q.owner.IsDeclaration() || r.fields.Owners != nil && r.graph.Scope.Files[q.Path].Values.Values[q.Span].Op == ir.MemberValue {
		return r.resolve(q)
	}
	targets, member, err := r.actual(q)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return r.resolve(q)
	}
	var proofs []dispatchProof
	for _, t := range targets {
		proofs = append(proofs, dispatchProof{UseBinding: ir.UseBinding{Target: t.Ref, Confidence: t.Confidence.Weaker(confidence), Basis: basis, Location: &q.SourceLocation}, member: member})
	}
	return proofs, nil
}

// +spec=Substitute only this application's arguments, and require a
// callable on every normal return path. Recursive calls cannot prove themselves.
// +link=component://docs/analysis.md#返回值来源
func (r *dispatchResolver) returned(q valueRead) ([]dispatchProof, error) {
	g := r.graph
	ref, ok := g.ResultBindings[q.SourceLocation]
	if !ok {
		return nil, nil
	}
	for f := q.frame; f != nil; f = f.parent {
		if err := g.ChargeFlow(1); err != nil {
			return nil, err
		}
		if f.site == q.SourceLocation {
			return nil, nil
		}
	}
	owner := g.Scope.Files[ref.Path]
	name := owner.Declarations[ref.Declaration].NameSpan
	params := owner.Values.ParameterSites[name]
	if err := g.ChargeFlow(1 + len(params)); err != nil {
		return nil, err
	}
	frame := &application{site: q.SourceLocation, target: ref, slots: make(map[ir.Span]int, len(params)), parent: q.frame}
	for i, p := range params {
		if p.End != 0 {
			frame.slots[p] = i
		}
	}
	fn := g.Flow[ref.Path].Functions[name]
	result := valueRead{SourceLocation: ir.SourceLocation{Path: ref.Path}, key: q.key, frame: frame}
	proofs, err := r.alternatives(result, fn.Returns)
	if err != nil {
		return nil, err
	}
	for i := range proofs {
		proofs[i].Basis = "callable_result"
		proofs[i].Location = &q.SourceLocation
	}
	return proofs, nil
}

func (r *dispatchResolver) alternatives(q valueRead, sites []ir.Span) ([]dispatchProof, error) {
	var out []dispatchProof
	for _, site := range sites {
		q.Span = site
		proofs, err := r.value(q)
		if err != nil || len(proofs) == 0 {
			return nil, err
		}
		if err := r.graph.ChargeFlow(len(proofs)); err != nil {
			return nil, err
		}
		out = append(out, proofs...)
	}
	return out, nil
}

// Only a direct field with no later spread can prove a stored function.
func (r *dispatchResolver) actual(q valueRead) ([]bindingTarget, bool, error) {
	if q.key != "" {
		v := r.graph.Scope.Files[q.Path].Values
		if v.Values[q.Span].Op == ir.ValueName {
			writes, err := flow.MemberSources(r.graph, ir.ExpressionKey{Path: q.Path, Span: q.Span}, q.key)
			if err != nil || writes != nil {
				return nil, false, err
			}
			sources := r.graph.ValueSources(q.SourceLocation)
			if len(sources) != 1 {
				return nil, false, nil
			}
			q.Span = sources[0]
			if expr := v.Values[q.Span]; expr.Op == ir.AliasValue {
				q.Span = expr.Input
			}
		}
		obj := v.Literals[q.Span]
		field, ok := obj.Fields[q.key]
		if !ok || obj.Filter != nil || field.AfterSpreads != len(obj.Spreads) {
			return nil, false, nil
		}
		receiver := ir.Type{Structural: ir.ExpressionKey{Path: q.Path, Span: q.Span}, Confidence: ir.Constrained}
		targets, err := r.memberTargets(types.DirectField(receiver, field, true))
		return targets, field.Declaration >= 0, err
	}
	b, err := r.operand(q.SourceLocation)
	return b.Targets, false, err
}
