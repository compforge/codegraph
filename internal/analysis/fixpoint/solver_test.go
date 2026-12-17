package fixpoint

import (
	"slices"
	"testing"
)

// +case=Two different analyses can form a cycle. The first read observes
// no evidence. A later change wakes the reader once, regardless of read count.
// +link=component://docs/compiler.md#固定点求解
func TestSolverMutualDependencies(t *testing.T) {
	for _, seeded := range []bool{false, true} {
		var solver Solver
		var name *Fact[string]
		var visits []string
		flag := Seed(&solver, false, func(b *bool) (bool, error) {
			visits = append(visits, "flag")
			name.Read(&solver)
			next := *name.Read(&solver) != ""
			changed := *b != next
			*b = next
			return changed, nil
		})
		name = Seed(&solver, "", func(s *string) (bool, error) {
			visits = append(visits, "name")
			if (*flag.Read(&solver) || seeded) && *s == "" {
				*s = "Job"
				return true, nil
			}
			return false, nil
		})
		if err := solver.Solve(t.Context()); err != nil {
			t.Fatal(err)
		}
		want := []string{"flag", "name"}
		if seeded {
			want = append(want, "flag", "name")
		}
		if flag.Value != seeded || !slices.Equal(visits, want) || len(name.task.State.users) != 1 {
			t.Fatalf("seed=%t flag=%t visits=%v subscriptions=%d", seeded, flag.Value, visits, len(name.task.State.users))
		}
	}
}
