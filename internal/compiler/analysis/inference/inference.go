package inference

import (
	"context"

	"github.com/compforge/codegraph/internal/compiler/analysis/fixpoint"
	"github.com/compforge/codegraph/internal/compiler/ir"
)

// A rule reads the current approximation of its inputs. It must be monotone
// and must not mutate returned sets. Empty means no supporting proof yet.
type ReadType func(ir.ExpressionKey) ir.TypeSet
type TypeRule func(ir.ExpressionKey, ReadType) (ir.TypeSet, error)

type expression struct {
	key     ir.ExpressionKey
	inputs  fixpoint.Inputs[ir.ExpressionKey]
	types   ir.TypeSet
	readers []*fixpoint.Task[expression]
}

type expressions struct {
	values *ir.ValueGraph
	tasks  map[ir.ExpressionKey]*fixpoint.Task[expression]
	queue  fixpoint.Worklist[expression]
}

func Solve(ctx context.Context, values *ir.ValueGraph, root ir.ExpressionKey, rule TypeRule) error {
	if _, ok := values.Lookup(root); ok {
		return ctx.Err()
	}
	run := expressions{values: values}
	run.schedule(root)
	if err := run.solve(ctx, rule); err != nil {
		return err
	}
	run.publish()
	return nil
}

func (r *expressions) schedule(key ir.ExpressionKey) *fixpoint.Task[expression] {
	if task := r.tasks[key]; task != nil {
		return task
	}
	if r.tasks == nil {
		r.tasks = make(map[ir.ExpressionKey]*fixpoint.Task[expression])
	}
	task := &fixpoint.Task[expression]{State: expression{key: key}}
	r.tasks[key] = task
	r.queue.Schedule(task)
	return task
}

// +spec=Only a new type or stronger evidence wakes readers. Record each
// dependency once, including cache hits and reads of unresolved operands.
// +link=component://docs/compiler/README.md#固定点求解
func (r *expressions) solve(ctx context.Context, rule TypeRule) error {
	return r.queue.Solve(ctx, func(task *fixpoint.Task[expression]) error {
		if err := r.values.Charge(1); err != nil {
			return err
		}
		f := &task.State
		read := func(key ir.ExpressionKey) ir.TypeSet {
			first := f.inputs.Add(key)
			if v, ok := r.values.Lookup(key); ok {
				return v.Types
			}
			input := &r.schedule(key).State
			if first {
				input.readers = append(input.readers, task)
			}
			return input.types
		}
		produced, err := rule(f.key, read)
		if err != nil {
			return err
		}
		if err := r.values.Charge(len(produced)); err != nil {
			return err
		}
		changed := false
		for _, candidate := range produced {
			if f.types.Merge(candidate) {
				changed = true
			}
		}
		if changed {
			for _, reader := range f.readers {
				r.queue.Schedule(reader)
			}
		}
		return nil
	})
}

func (r *expressions) publish() {
	for key, task := range r.tasks {
		f := &task.State
		r.values.Record(key, ir.Value{Inputs: f.inputs.Values(), Types: f.types})
	}
}
