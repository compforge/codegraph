package semantic

import (
	"context"
	"slices"
)

// A rule reads the current approximation of its inputs. It must be monotone
// and must not mutate returned sets. Empty means no supporting proof yet.
type ReadType func(ExpressionKey) TypeSet
type TypeRule func(ExpressionKey, ReadType) (TypeSet, error)

func (f *ValueGraph) charge(count int) error {
	if f.limit > 0 && count > f.limit-f.Steps {
		return &LimitError{"TypeSteps", f.Steps, count, f.limit}
	}
	f.Steps += count
	return nil
}

func (old Type) SameType(next Type) bool {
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

// Solve evaluates only the dependencies reachable from root. A cycle with no
// seed settles at empty. Commit even empty answers only at the fixed point.
// +spec=A candidate or stronger proof wakes dependents. A failed solve publishes no partial types.
// +link=component://docs/compiler.md
func (f *ValueGraph) Solve(ctx context.Context, root ExpressionKey, rule TypeRule) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := f.Lookup(root); ok {
		return nil
	}
	type task struct {
		expr   ExpressionKey
		value  Value
		queued bool
		users  []*task
	}
	pending := map[ExpressionKey]*task{}
	queue := make([]*task, 0, 8)
	enqueue := func(t *task) {
		if !t.queued {
			t.queued = true
			queue = append(queue, t)
		}
	}
	discover := func(e ExpressionKey) *task {
		if t := pending[e]; t != nil {
			return t
		}
		t := &task{expr: e}
		pending[e] = t
		enqueue(t)
		return t
	}
	discover(root)
	for head := 0; head < len(queue); head++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := f.charge(1); err != nil {
			return err
		}
		current := queue[head]
		current.queued = false
		read := func(e ExpressionKey) TypeSet {
			first := !slices.Contains(current.value.Inputs, e)
			if first {
				current.value.Inputs = append(current.value.Inputs, e)
			}
			if t, ok := f.Lookup(e); ok {
				return t.Types
			}
			input := discover(e)
			if first {
				input.users = append(input.users, current)
			}
			return input.value.Types
		}
		produced, err := rule(current.expr, read)
		if err != nil {
			return err
		}
		if err := f.charge(len(produced)); err != nil {
			return err
		}
		for _, candidate := range produced {
			if current.value.Types.merge(candidate) {
				for _, dependent := range current.users {
					enqueue(dependent)
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for e, t := range pending {
		f.known[e] = t.value
	}
	return nil
}
