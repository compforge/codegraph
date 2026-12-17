package semantic

import (
	"context"
	"fmt"
	"slices"

	"github.com/compforge/codegraph/internal/analysis/fixpoint"
)

// A rule reads the current approximation of its inputs. It must be monotone
// and must not mutate returned sets. Empty means no supporting proof yet.
type ReadType func(ExpressionKey) TypeSet
type TypeRule func(ExpressionKey, ReadType) (TypeSet, error)

// Charge accounts for type work done by a language rule or a solver task.
func (f *ValueGraph) Charge(count int) error {
	if f.limit > 0 && count > f.limit-f.Steps {
		return &LimitError{"TypeSteps", f.Steps, count, f.limit}
	}
	f.Steps += count
	return nil
}

func (old Type) SameType(next Type) bool {
	if old.Compound != next.Compound {
		if old.Compound == nil || next.Compound == nil || old.Compound.Kind != next.Compound.Kind ||
			!slices.EqualFunc(old.Compound.Parts, next.Compound.Parts, Type.SameType) {
			return false
		}
	}
	return old.Symbol == next.Symbol && old.Structural == next.Structural && old.Application == next.Application &&
		slices.Equal(old.Layers, next.Layers) && slices.EqualFunc(old.Filters, next.Filters, MemberFilter.equal)
}

func (set *TypeSet) merge(next Type) bool {
	for i, old := range *set {
		if !old.SameType(next) {
			continue
		}
		if old.Confidence.Stronger(next.Confidence) == old.Confidence {
			return false
		}
		(*set)[i] = next
		return true
	}
	*set = append(*set, next)
	return true
}

// MemberKey identifies a lookup before filtering by read, write or call.
// A synthetic selector has no token to publish, but still has a receiver and name.
type MemberKey struct {
	Receiver ExpressionKey
	Selector Span
	Name     string
}

func (m MemberKey) site() SourceLocation {
	return SourceLocation{Path: m.Receiver.Path, Span: m.Selector}
}

type ReadMember func(MemberKey) Selection

// Inference couples expression and member analyses over the same snapshot.
// A member rule needs a single receiver whose proof may strengthen. Languages
// supporting multiple receiver types can run expression inference alone.
type Inference struct {
	Values     *ValueGraph
	Selections map[SourceLocation]Selection
	Expression func(ExpressionKey, ReadType, ReadMember) (TypeSet, error)
	Member     func(Type, string) ([]MethodTarget, error)
}

func (f *ValueGraph) Solve(ctx context.Context, root ExpressionKey, rule TypeRule) error {
	return Inference{Values: f, Expression: func(key ExpressionKey, read ReadType, _ ReadMember) (TypeSet, error) {
		return rule(key, read)
	}}.Solve(ctx, root)
}

type expressionFact struct {
	key   ExpressionKey
	value Value
}

type memberFact struct {
	key       MemberKey
	selection Selection
}

type inferenceRun struct {
	Inference
	solver  fixpoint.Solver
	values  map[ExpressionKey]*fixpoint.Fact[expressionFact]
	members map[MemberKey]*fixpoint.Fact[memberFact]
}

func (i Inference) Solve(ctx context.Context, root ExpressionKey) error {
	if _, ok := i.Values.Lookup(root); ok {
		return ctx.Err()
	}
	run := inferenceRun{Inference: i}
	run.expression(root)
	return run.solve(ctx)
}

// SolveMembers shares pending facts across the selected uses of a document.
// A reference and a call at the same selector seed just one analysis.
func (i Inference) SolveMembers(ctx context.Context, roots []MemberKey) error {
	run := inferenceRun{Inference: i}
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

func (r *inferenceRun) expression(key ExpressionKey) *fixpoint.Fact[expressionFact] {
	if f := r.values[key]; f != nil {
		return f
	}
	if r.values == nil {
		r.values = make(map[ExpressionKey]*fixpoint.Fact[expressionFact])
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

func (r *inferenceRun) readType(key ExpressionKey) TypeSet {
	if v, ok := r.Values.Lookup(key); ok {
		return v.Types
	}
	return r.expression(key).Read(&r.solver).value.Types
}

func (r *inferenceRun) readMember(key MemberKey) Selection {
	if s := r.Selections[key.site()]; s.Known {
		return s
	}
	return r.member(key).Read(&r.solver).selection
}

func (r *inferenceRun) evaluate(f *expressionFact) (bool, error) {
	if err := r.Values.Charge(1); err != nil {
		return false, err
	}
	read := func(key ExpressionKey) TypeSet {
		if !slices.Contains(f.value.Inputs, key) {
			f.value.Inputs = append(f.value.Inputs, key)
		}
		return r.readType(key)
	}
	produced, err := r.Expression(f.key, read, r.readMember)
	if err != nil {
		return false, err
	}
	if err := r.Values.Charge(len(produced)); err != nil {
		return false, err
	}
	changed := false
	for _, candidate := range produced {
		if f.value.Types.merge(candidate) {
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
	if f.selection.Known && f.selection.Receiver.Confidence == t.Confidence {
		return false, nil
	}
	selection, err := r.lookup(t, f.key.Name)
	if err != nil {
		return false, err
	}
	f.selection = selection
	return true, nil
}

// +spec=Publish the entire dependency closure only after both analyses converge.
// +why=A partial selection can suppress fallback or leak a stale call target.
// +link=component://docs/compiler.md#固定点求解
func (r *inferenceRun) solve(ctx context.Context) error {
	if err := r.solver.Solve(ctx); err != nil {
		return err
	}
	for key, f := range r.values {
		r.Values.known[key] = f.Value.value
	}
	for key, f := range r.members {
		if s := f.Value.selection; s.Known && key.Selector.End > key.Selector.Start {
			r.Selections[key.site()] = s
		}
	}
	return nil
}
