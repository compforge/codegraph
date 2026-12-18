package flow

import (
	"context"
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Converged conditions belong to individual loads. Writes invalidate
// later reads without changing the snapshot at an earlier load.
func TestFlowConditions(t *testing.T) {
	var cfg ir.ControlFlow
	x := ir.FlowVariable{Name: "x"}
	guard := ir.Guard{Variable: x, Predicate: ir.Predicate{Kind: ir.Truthiness, Member: "ok"}}
	yes, no := cfg.Split(cfg.Entry(), ir.Span{}, &guard, true)
	load := func(at, pos int) { cfg.Access(at, x, ir.Span{Start: pos, End: pos + 1}, ir.LoadName) }
	load(yes, 1)
	load(no, 2)
	cfg.Access(yes, x, ir.Span{}, ir.StoreMember)
	load(yes, 3)
	load(cfg.Join(yes, no), 4)
	for _, tc := range []struct {
		name          string
		budget, limit int
		want          error
	}{
		{"complete", 100, 2, nil}, {"evidence", 100, 1, ir.ErrEvidenceLimit}, {"flow", 1, 2, &ir.LimitError{}}, {"cancel", 100, 2, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.want == context.Canceled {
				cancel()
			}
			g := ir.NewGraph(ir.BuildScope{}, ir.Limits{FlowSteps: tc.budget})
			g.Flow["app"] = cfg
			err := FindConditions(ctx, g, []string{"app"}, tc.limit)
			if _, ok := tc.want.(*ir.LimitError); ok {
				var limit *ir.LimitError
				if !errors.As(err, &limit) || limit.Resource != "FlowSteps" {
					t.Fatalf("unexpected limit: %v", err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			cond := g.Conditions["app"]
			if tc.want != nil {
				if cond != nil || g.ProofCount() != 0 {
					t.Fatal("published partial conditions")
				}
				return
			}
			left, right := cond[ir.Span{Start: 1, End: 2}], cond[ir.Span{Start: 2, End: 3}]
			if len(cond) != 2 || len(left) != 1 || len(right) != 1 || !left[0].Positive || right[0].Positive || g.ProofCount() != 2 {
				t.Fatalf("conditions: %+v", cond)
			}
		})
	}
}
