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
	inputs []*Task[analysis]
	users  []*Task[analysis]
}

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
// Check the reader's small set of inputs, not a popular fact's entire fan-out.
func (f *Fact[T]) Read(s *Solver) *T {
	reader := &s.current.State
	if !slices.Contains(reader.inputs, &f.task) {
		reader.inputs = append(reader.inputs, &f.task)
		f.task.State.users = append(f.task.State.users, s.current)
	}
	return &f.Value
}

// +spec=Only a changed fact schedules its readers, including itself on a cycle.
// +link=component://docs/compiler.md#固定点求解
func (s *Solver) Solve(ctx context.Context) error {
	return s.work.Solve(ctx, func(t *Task[analysis]) error {
		s.current = t
		changed, err := t.State.visit()
		s.current = nil
		if err == nil && changed {
			for _, user := range t.State.users {
				s.work.Schedule(user)
			}
		}
		return err
	})
}
