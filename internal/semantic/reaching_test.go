package semantic

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// +case=A join preserves a missing value, and a later store begins a new definition.
func TestReachingDefinitions(t *testing.T) {
	first, second := Span{1, 2}, Span{3, 4}
	before, after := Span{5, 6}, Span{7, 8}
	var flow ControlFlow
	start := flow.Entry()
	name := FlowVariable{Name: "f"}
	flow.Access(start, name, first, StoreName)
	yes, no := flow.Split(start, Span{}, nil, true)
	flow.Access(yes, name, Span{}, DeleteName)
	flow.Exit = flow.Join(yes, no)
	flow.Access(flow.Exit, name, before, LoadName)
	flow.Access(flow.Exit, name, second, StoreName)
	flow.Access(flow.Exit, name, after, LoadName)
	for _, tc := range []struct {
		name         string
		steps, limit int
		want         error
	}{
		{"complete", 100, 2, nil}, {"evidence", 100, 1, ErrEvidenceLimit}, {"steps", 1, 2, &LimitError{Resource: "FlowSteps"}}, {"cancel", 100, 2, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.want == context.Canceled {
				cancel()
			}
			g := NewGraph(BuildScope{}, Limits{FlowSteps: tc.steps})
			g.Flow["file"] = flow
			err := FindReachingDefinitions(ctx, g, []string{"file"}, tc.limit)
			if want, check := tc.want.(*LimitError); check {
				var limit *LimitError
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
			if !a.MayBeUnbound || !slices.Equal(a.Sites, []Span{first}) || b.MayBeUnbound || !slices.Equal(b.Sites, []Span{second}) {
				t.Fatalf("unexpected definitions %+v", result)
			}
		})
	}
}

// +case=An unreachable write contributes no evidence. A loop read before
// a store must include the back edge even when the block output is stable.
func TestReachingFixedPoint(t *testing.T) {
	var flow ControlFlow
	v := FlowVariable{Name: "f"}
	first, second, read := Span{1, 2}, Span{3, 4}, Span{5, 6}
	entry := flow.Entry()
	flow.Access(entry, v, first, StoreName)
	head := flow.Next(entry)
	flow.Access(head, v, read, LoadName)
	flow.Access(head, v, second, StoreName)
	dead := flow.block()
	flow.Access(dead, v, Span{7, 8}, StoreName)
	flow.Connect(dead, head)
	flow.Connect(head, head)
	flow.Exit = -1
	g := NewGraph(BuildScope{}, Limits{FlowSteps: 100})
	g.Flow["app"] = flow
	if err := FindReachingDefinitions(t.Context(), g, []string{"app"}, 2); err != nil {
		t.Fatal(err)
	}
	got := g.Index.Reaching["app"]
	if !got.NoNormalExit || !slices.Equal(got.Uses[read].Sites, []Span{first, second}) || g.proofs != 2 {
		t.Fatalf("unexpected loop evidence: %+v, proofs=%d", got, g.proofs)
	}
}
