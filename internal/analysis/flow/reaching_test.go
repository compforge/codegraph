package flow

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=A join preserves a missing value, and a later store begins a new definition.
func TestReachingDefinitions(t *testing.T) {
	first, second := ir.Span{Start: 1, End: 2}, ir.Span{Start: 3, End: 4}
	before, after := ir.Span{Start: 5, End: 6}, ir.Span{Start: 7, End: 8}
	var flow ir.ControlFlow
	start := flow.Entry()
	name := ir.FlowVariable{Name: "f"}
	flow.Access(start, name, first, ir.StoreName)
	yes, no := flow.Split(start, ir.Span{}, nil, true)
	flow.Access(yes, name, ir.Span{}, ir.DeleteName)
	flow.Exit = flow.Join(yes, no)
	flow.Access(flow.Exit, name, before, ir.LoadName)
	flow.Access(flow.Exit, name, second, ir.StoreName)
	flow.Access(flow.Exit, name, after, ir.LoadName)
	for _, tc := range []struct {
		name         string
		steps, limit int
		want         error
	}{
		{"complete", 100, 2, nil}, {"evidence", 100, 1, ir.ErrEvidenceLimit}, {"steps", 1, 2, &ir.LimitError{Resource: "FlowSteps"}}, {"cancel", 100, 2, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.want == context.Canceled {
				cancel()
			}
			g := ir.NewGraph(ir.BuildScope{}, ir.Limits{FlowSteps: tc.steps})
			g.Flow["file"] = flow
			err := FindReachingDefinitions(ctx, g, []string{"file"}, tc.limit)
			if want, check := tc.want.(*ir.LimitError); check {
				var limit *ir.LimitError
				if !errors.As(err, &limit) || limit.Resource != want.Resource {
					t.Fatalf("got %v, want %s limit", err, want.Resource)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			result, ok := g.Index.Reaching["file"]
			if tc.want != nil {
				if ok {
					t.Fatal("partial definitions installed")
				}
				return
			}
			a, b := result.Uses[before], result.Uses[after]
			if !a.MayBeUnbound || !slices.Equal(a.Sites, []ir.Span{first}) || b.MayBeUnbound || !slices.Equal(b.Sites, []ir.Span{second}) {
				t.Fatalf("unexpected definitions %+v", result)
			}
		})
	}
}

// +case=An unreachable write contributes no evidence. A loop read before
// a store must include the back edge even when the block output is stable.
func TestReachingFixedPoint(t *testing.T) {
	var flow ir.ControlFlow
	v := ir.FlowVariable{Name: "f"}
	first, second, read := ir.Span{Start: 1, End: 2}, ir.Span{Start: 3, End: 4}, ir.Span{Start: 5, End: 6}
	entry := flow.Entry()
	flow.Access(entry, v, first, ir.StoreName)
	head := flow.Next(entry)
	flow.Access(head, v, read, ir.LoadName)
	flow.Access(head, v, second, ir.StoreName)
	dead := flow.Next(-1)
	flow.Access(dead, v, ir.Span{Start: 7, End: 8}, ir.StoreName)
	flow.Connect(dead, head)
	flow.Connect(head, head)
	flow.Exit = -1
	g := ir.NewGraph(ir.BuildScope{}, ir.Limits{FlowSteps: 100})
	g.Flow["app"] = flow
	if err := FindReachingDefinitions(t.Context(), g, []string{"app"}, 2); err != nil {
		t.Fatal(err)
	}
	got := g.Index.Reaching["app"]
	if !got.NoNormalExit || !slices.Equal(got.Uses[read].Sites, []ir.Span{first, second}) || g.ProofCount() != 2 {
		t.Fatalf("unexpected loop evidence: %+v, proofs=%d", got, g.ProofCount())
	}
}
