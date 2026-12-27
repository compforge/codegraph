package fixpoint

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// +case=A back edge can revisit the active task. Notifications of tasks
// still pending preserve their original FIFO positions.
// +link=component://docs/compiler/README.md#固定点求解
func TestScheduleDuringSolve(t *testing.T) {
	var work Worklist[int]
	tasks := [3]Task[int]{{State: 0}, {State: 1}, {State: 2}}
	work.Schedule(&tasks[0])
	work.Schedule(&tasks[1])
	work.Schedule(&tasks[0])
	var visits []int
	err := work.Solve(t.Context(), func(task *Task[int]) error {
		visits = append(visits, task.State)
		switch len(visits) {
		case 1:
			work.Schedule(&tasks[2])
			work.Schedule(&tasks[0])
			work.Schedule(&tasks[1])
		case 2:
			work.Schedule(&tasks[2])
		case 3:
			work.Schedule(&tasks[1])
			work.Schedule(&tasks[0])
		}
		return nil
	})
	if err != nil || !slices.Equal(visits, []int{0, 1, 2, 0, 1}) {
		t.Fatalf("visits=%v err=%v", visits, err)
	}
}

func TestSolveStopsAtFailure(t *testing.T) {
	failure := errors.New("transfer failed")
	for _, cause := range []error{failure, context.Canceled} {
		ctx, cancel := context.WithCancel(t.Context())
		var work Worklist[int]
		tasks := [3]Task[int]{{State: 0}, {State: 1}, {State: 2}}
		work.Schedule(&tasks[0])
		work.Schedule(&tasks[1])
		visits := 0
		err := work.Solve(ctx, func(*Task[int]) error {
			visits++
			if cause == failure {
				return failure
			}
			cancel()
			return nil
		})
		cancel()
		if !errors.Is(err, cause) || visits != 1 {
			t.Fatalf("cause=%v visits=%d err=%v", cause, visits, err)
		}
	}
}
