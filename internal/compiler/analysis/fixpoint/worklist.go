// Package fixpoint drives monotone analyses to convergence.
package fixpoint

import "context"

// Task gives a fact a stable identity for one solve. The analysis owns State.
// Keep tasks in one worklist and do not copy them while scheduled.
type Task[T any] struct {
	State T
	next  *Task[T]
}

// Worklist links pending tasks directly, including tasks discovered during a
// visit. Its zero value is ready for use.
type Worklist[T any] struct {
	head, tail *Task[T]
}

// Schedule coalesces notifications. A visit always reads the latest state.
func (w *Worklist[T]) Schedule(t *Task[T]) {
	if t.next != nil || t == w.tail {
		return
	}
	if w.tail == nil {
		w.head = t
	} else {
		w.tail.next = t
	}
	w.tail = t
}

// Solve visits scheduled tasks in FIFO order. Discard local state on any
// error. The final cancellation check covers cancellation in the last visit.
// +spec=A task becomes eligible again before its transfer runs.
// +why=A self-loop may strengthen its own input during the visit.
// +link=component://docs/compiler/README.md#固定点求解
func (w *Worklist[T]) Solve(ctx context.Context, visit func(*Task[T]) error) error {
	for w.head != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		t := w.head
		w.head = t.next
		t.next = nil
		if w.head == nil {
			w.tail = nil
		}
		if err := visit(t); err != nil {
			return err
		}
	}
	return ctx.Err()
}
