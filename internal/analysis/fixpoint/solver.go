package fixpoint

import (
	"context"
	"slices"
)

// A Solver shares a worklist across analyses with different fact types.
// The zero value is ready for a single solve.
type Solver struct {
	work    Worklist[analysis]
	current *Task[analysis]
}

type analysis struct {
	visit  func() (bool, error)
	inputs Inputs[*Task[analysis]]
	users  []*Task[analysis]
}

// Inputs records distinct dependencies in first-read order. Most expressions
// have few operands. Wide array literals need indexed membership to avoid
// rescanning every preceding element on every solver visit.
// +link=component://docs/analysis.md#数组元素类型
type Inputs[T comparable] struct {
	ordered []T
	seen    map[T]struct{}
}

func (s *Inputs[T]) Add(key T) bool {
	const small = 16
	if s.seen != nil {
		if _, ok := s.seen[key]; ok {
			return false
		}
	} else {
		if slices.Contains(s.ordered, key) {
			return false
		}
		if len(s.ordered) == small {
			s.seen = make(map[T]struct{}, 2*small)
			for _, k := range s.ordered {
				s.seen[k] = struct{}{}
			}
		}
	}
	if s.seen != nil {
		s.seen[key] = struct{}{}
	}
	s.ordered = append(s.ordered, key)
	return true
}

// Values shares the ordered inputs with the consumer after convergence.
func (s *Inputs[T]) Values() []T { return s.ordered }

// Fact pairs the result at a program point with the analysis producing it.
type Fact[T any] struct {
	Value T
	task  Task[analysis]
}

// Seed schedules the first visit. The rule joins evidence into its own
// fact and reports whether the result changed.
func Seed[T any](s *Solver, initial T, visit func(*T) (bool, error)) *Fact[T] {
	f := &Fact[T]{Value: initial}
	f.task.State.visit = func() (bool, error) { return visit(&f.Value) }
	s.work.Schedule(&f.task)
	return f
}

// Read subscribes the running analysis even if the input is still empty.
// Deduplicate at the reader so popular facts never scan their fan-out.
func (f *Fact[T]) Read(s *Solver) *T {
	reader := &s.current.State
	if reader.inputs.Add(&f.task) {
		f.task.State.users = append(f.task.State.users, s.current)
	}
	return &f.Value
}

// Notify schedules readers when a fact gains evidence between solves.
func (f *Fact[T]) Notify(s *Solver) {
	s.notify(&f.task)
}

func (s *Solver) notify(t *Task[analysis]) {
	for _, user := range t.State.users {
		s.work.Schedule(user)
	}
}

// +spec=Only a changed fact schedules its readers, including itself on a cycle.
// +link=component://docs/compiler.md#固定点求解
func (s *Solver) Solve(ctx context.Context) error {
	return s.work.Solve(ctx, func(t *Task[analysis]) error {
		s.current = t
		changed, err := t.State.visit()
		s.current = nil
		if err == nil && changed {
			s.notify(t)
		}
		return err
	})
}
