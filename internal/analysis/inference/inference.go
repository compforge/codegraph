package inference

import (
	"context"
	"fmt"

	"github.com/compforge/codegraph/internal/analysis/fixpoint"
	"github.com/compforge/codegraph/internal/ir"
)

// A rule reads the current approximation of its inputs. It must be monotone
// and must not mutate returned sets. Empty means no supporting proof yet.
type ReadType func(ir.ExpressionKey) ir.TypeSet
type TypeRule func(ir.ExpressionKey, ReadType) (ir.TypeSet, error)

// MemberKey identifies a lookup before filtering by read, write or call.
// A synthetic selector has no token to publish, but still has a receiver and name.
type MemberKey struct {
	Receiver ir.ExpressionKey
	Selector ir.Span
	Name     string
}

func (m MemberKey) site() ir.SourceLocation {
	return ir.SourceLocation{Path: m.Receiver.Path, Span: m.Selector}
}

type ReadMember func(MemberKey) ir.Selection

// Analysis couples expression and member analyses over the same snapshot.
// A member rule needs a single receiver whose proof may strengthen. Languages
// supporting multiple receiver types can run expression inference alone.
type Analysis struct {
	Values     *ir.ValueGraph
	Selections map[ir.SourceLocation]ir.Selection
	Expression func(ir.ExpressionKey, ReadType, ReadMember) (ir.TypeSet, error)
	// OuterType proves a container independently of unresolved contents.
	// Use it only when ordinary inference has reached a fixed point.
	OuterType func(ir.ExpressionKey, ReadMember) ir.TypeSet
	// Apparent resolves the member scope without changing the expression fact.
	Apparent func(ir.ExpressionKey, ir.Type, ReadType) (ir.Type, error)
	// A member may depend on additional operands. Leave Known false while
	// any required input is pending so the worklist can retry the lookup.
	Member func(ir.Type, string, ReadType) (ir.Selection, error)
	// AtRead attaches the reaching writes once for all consumers of the selector.
	AtRead func(ir.ExpressionKey, ir.Type, string, ir.Selection) (ir.Selection, error)
	// Widen checks a missing key against the other alternatives at this read.
	Widen func(ir.Selection, string, ReadType) (ir.Selection, error)
}

func Solve(ctx context.Context, f *ir.ValueGraph, root ir.ExpressionKey, rule TypeRule) error {
	return Analysis{Values: f, Expression: func(key ir.ExpressionKey, read ReadType, _ ReadMember) (ir.TypeSet, error) {
		return rule(key, read)
	}}.Solve(ctx, root)
}

type expressionFact struct {
	key    ir.ExpressionKey
	inputs fixpoint.Inputs[ir.ExpressionKey]
	types  ir.TypeSet
	outer  ir.TypeSet
}

type memberFact struct {
	key       MemberKey
	selection ir.Selection
}

type inferenceRun struct {
	Analysis
	solver  fixpoint.Solver
	pending []*fixpoint.Fact[expressionFact]
	values  map[ir.ExpressionKey]*fixpoint.Fact[expressionFact]
	members map[MemberKey]*fixpoint.Fact[memberFact]
}

func (i Analysis) Solve(ctx context.Context, root ir.ExpressionKey) error {
	if _, ok := i.Values.Lookup(root); ok {
		return ctx.Err()
	}
	run := inferenceRun{Analysis: i}
	run.expression(root)
	return run.solve(ctx)
}

// SolveMembers shares pending facts across the selected uses of a document.
// A reference and a call at the same selector seed just one analysis.
func (i Analysis) SolveMembers(ctx context.Context, roots []MemberKey) error {
	run := inferenceRun{Analysis: i}
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !i.Selections[root.site()].Known {
			run.member(root)
		}
	}
	return run.solve(ctx)
}

func (r *inferenceRun) expression(key ir.ExpressionKey) *fixpoint.Fact[expressionFact] {
	if f := r.values[key]; f != nil {
		return f
	}
	if r.values == nil {
		r.values = make(map[ir.ExpressionKey]*fixpoint.Fact[expressionFact])
	}
	f := fixpoint.Seed(&r.solver, expressionFact{key: key}, r.evaluate)
	r.values[key] = f
	return f
}

func (r *inferenceRun) member(key MemberKey) *fixpoint.Fact[memberFact] {
	if f := r.members[key]; f != nil {
		return f
	}
	if r.members == nil {
		r.members = make(map[MemberKey]*fixpoint.Fact[memberFact])
	}
	f := fixpoint.Seed(&r.solver, memberFact{key: key}, r.selectMember)
	r.members[key] = f
	return f
}

func (r *inferenceRun) readType(key ir.ExpressionKey) ir.TypeSet {
	if v, ok := r.Values.Lookup(key); ok {
		return v.Types
	}
	return r.expression(key).Read(&r.solver).types
}

func (r *inferenceRun) readMember(key MemberKey) ir.Selection {
	if s := r.Selections[key.site()]; s.Known {
		return s
	}
	return r.member(key).Read(&r.solver).selection
}

func (r *inferenceRun) evaluate(f *expressionFact) (bool, error) {
	if err := r.Values.Charge(1); err != nil {
		return false, err
	}
	// Once the outer type has been committed, a cycle through its own
	// consumers cannot independently prove a more specific element.
	if f.outer != nil && len(f.types) != 0 {
		return false, nil
	}
	read := func(key ir.ExpressionKey) ir.TypeSet {
		f.inputs.Add(key)
		return r.readType(key)
	}
	produced, err := r.Expression(f.key, read, r.readMember)
	if err != nil {
		return false, err
	}
	if err := r.Values.Charge(len(produced)); err != nil {
		return false, err
	}
	if len(produced) == 0 {
		if len(f.types) == 0 && r.OuterType != nil {
			outer := r.OuterType(f.key, r.readMember)
			if len(outer) > 0 && f.outer == nil {
				r.pending = append(r.pending, r.values[f.key])
			}
			f.outer = outer
		}
		return false, nil
	}
	f.outer = nil
	changed := false
	for _, candidate := range produced {
		if f.types.Merge(candidate) {
			changed = true
		}
	}
	return changed, nil
}

func (r *inferenceRun) selectMember(f *memberFact) (bool, error) {
	if err := r.Values.Charge(1); err != nil {
		return false, err
	}
	types := r.readType(f.key.Receiver)
	if len(types) == 0 {
		return false, nil
	}
	if len(types) != 1 {
		return false, fmt.Errorf("member %v requires a single monotone receiver", f.key)
	}
	t := types[0]
	if r.Apparent != nil && (t.Parameter.Owner.Path != "" || t.Compound != nil) {
		var err error
		t, err = r.Apparent(f.key.Receiver, t, r.readType)
		if err != nil || !t.Known() {
			return false, err
		}
	}
	// A solved top type has no member scope. Keep the same fallback
	// candidates as an unconstrained parameter, but honor outer layers.
	if t.IsUnknown() || t.Parameter.Owner.Path != "" && len(t.Layers) == 0 {
		return false, nil
	}
	selection, err := r.Lookup(t, f.key.Name, r.readType)
	if err != nil || !selection.Known {
		return false, err
	}
	// A spread can strengthen independently of the original receiver.
	if f.selection.Known && f.selection.Receiver.Confidence == selection.Receiver.Confidence {
		return false, nil
	}
	if r.AtRead != nil {
		selection, err = r.AtRead(f.key.Receiver, t, f.key.Name, selection)
		if err != nil {
			return false, err
		}
	}
	f.selection = selection
	return true, nil
}

// +spec=Publish the entire dependency closure only after both analyses converge.
// +why=A partial selection can suppress fallback or leak a stale call target.
// +link=component://docs/compiler.md#固定点求解
func (r *inferenceRun) solve(ctx context.Context) error {
	// +spec=A partial type must never compete with a complete type on the
	// same receiver. Commit it once and wake only its existing readers.
	// +link=component://docs/analysis.md#数组元素类型
	for {
		if err := r.solver.Solve(ctx); err != nil {
			return err
		}
		if len(r.pending) == 0 {
			break
		}
		for _, fact := range r.pending {
			f := &fact.Value
			if f.outer == nil {
				continue
			}
			if err := r.Values.Charge(len(f.outer)); err != nil {
				return err
			}
			f.types = f.outer
			fact.Notify(&r.solver)
		}
		r.pending = nil
	}
	for key, f := range r.values {
		r.Values.Record(key, ir.Value{Inputs: f.Value.inputs.Values(), Types: f.Value.types})
	}
	for key, f := range r.members {
		if s := f.Value.selection; s.Known && key.Selector.End > key.Selector.Start {
			r.Selections[key.site()] = s
		}
	}
	return nil
}

// +spec=Every constituent lookup consumes the same type budget as a plain receiver.
// A failed lookup cannot publish a partial set of branches.
// +link=component://docs/analysis.md#固定点求解
func (r Analysis) Lookup(t ir.Type, name string, read ReadType) (ir.Selection, error) {
	s := ir.Selection{Receiver: t, Known: true}
	// An array of alternative elements has one outer receiver. Only
	// an unwrapped composition needs separate lookups for each branch.
	if t.Compound == nil || len(t.Layers) != 0 {
		selected, err := r.Member(t, name, read)
		if err != nil {
			return ir.Selection{}, err
		}
		cost := len(selected.Members)
		if selected.Property != nil || selected.BuiltinProperty != nil {
			cost++
		}
		return selected, r.Values.Charge(cost)
	}
	if !t.AllowsMember(name) {
		return s, nil
	}
	if err := r.Values.Charge(len(t.Compound.Parts)); err != nil {
		return ir.Selection{}, err
	}
	missing := false
	s.BuiltinMethod = t.Compound.Kind == ir.Union && len(t.Compound.Parts) > 0
	for _, part := range t.Compound.Parts {
		part.Confidence = part.Confidence.Weaker(t.Confidence)
		child, err := r.Lookup(part, name, read)
		if err != nil || !child.Known {
			return ir.Selection{}, err
		}
		missing = missing || child.Receiver.Fresh && (!child.HasResult() || child.Optional)
		s.BuiltinMethod = s.BuiltinMethod && child.BuiltinMethod
		s.Parts = append(s.Parts, child)
	}
	if missing && t.Compound.Kind == ir.Union && r.Widen != nil {
		return r.Widen(s, name, read)
	}
	return s, nil
}
