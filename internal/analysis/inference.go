package analysis

import (
	"context"
	"slices"
)

// ExpressionKey identifies a detached operand, either a source span or a
// language-owned pointer to an immutable shape (including synthetic operands).
type ExpressionKey struct {
	Path string
	Span
	Shape Extension
}

// Type identifies a named or anonymous symbol with ordered outer layers,
// or a structural type interpreted by its language at the defining site.
type Type struct {
	Symbol     SymbolID
	Layers     []TypeLayer
	Filters    []MemberFilter
	Structural ExpressionKey
	// Application identifies the type arguments at their original lexical site.
	Application ExpressionKey
	Confidence  Confidence
}

type TypeSet []Type

// A rule reads the current approximation of its inputs. It must be monotone
// and must not mutate returned sets. Empty means no supporting proof yet.
type ReadType func(ExpressionKey) TypeSet
type TypeRule func(ExpressionKey, ReadType) (TypeSet, error)

type TypeFlow struct {
	known map[ExpressionKey]TypeSet
	Steps int
	limit int
}

func NewTypeFlow(limit int) TypeFlow {
	return TypeFlow{known: make(map[ExpressionKey]TypeSet), limit: limit}
}

func (f *TypeFlow) charge(count int) error {
	if f.limit > 0 && count > f.limit-f.Steps {
		return &LimitError{"TypeSteps", f.Steps, count, f.limit}
	}
	f.Steps += count
	return nil
}

func (set *TypeSet) merge(next Type) bool {
	for i, old := range *set {
		if old.Symbol != next.Symbol || old.Structural != next.Structural ||
			old.Application != next.Application || !slices.Equal(old.Layers, next.Layers) ||
			!slices.EqualFunc(old.Filters, next.Filters, MemberFilter.equal) {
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

// TypeOf solves only the dependencies reachable from root. A cycle with no
// seed settles at empty. Commit even empty answers only at the fixed point.
// +spec=A candidate or stronger proof wakes dependents. A failed solve publishes no partial types.
// +link=component://docs/build.md
func (f *TypeFlow) TypeOf(ctx context.Context, root ExpressionKey, rule TypeRule) (TypeSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t, ok := f.known[root]; ok {
		return t, nil
	}
	type task struct {
		expr   ExpressionKey
		set    TypeSet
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
			return nil, err
		}
		if err := f.charge(1); err != nil {
			return nil, err
		}
		current := queue[head]
		current.queued = false
		read := func(e ExpressionKey) TypeSet {
			if t, ok := f.known[e]; ok {
				return t
			}
			input := discover(e)
			for _, u := range input.users {
				if u == current {
					return input.set
				}
			}
			input.users = append(input.users, current)
			return input.set
		}
		produced, err := rule(current.expr, read)
		if err != nil {
			return nil, err
		}
		if err := f.charge(len(produced)); err != nil {
			return nil, err
		}
		for _, candidate := range produced {
			if current.set.merge(candidate) {
				for _, dependent := range current.users {
					enqueue(dependent)
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for e, t := range pending {
		f.known[e] = t.set
	}
	return f.known[root], nil
}
