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
	flow := ControlFlow{Exit: 3, Blocks: []BasicBlock{
		{Accesses: []FlowAccess{{Variable: FlowVariable{Name: "f"}, Kind: StoreName, Span: first}}},
		{Incoming: []FlowEdge{{From: 0}}, Accesses: []FlowAccess{{Variable: FlowVariable{Name: "f"}, Kind: DeleteName}}},
		{Incoming: []FlowEdge{{From: 0}}},
		{Incoming: []FlowEdge{{From: 1}, {From: 2}}, Accesses: []FlowAccess{
			{Variable: FlowVariable{Name: "f"}, Kind: LoadName, Span: before},
			{Variable: FlowVariable{Name: "f"}, Kind: StoreName, Span: second},
			{Variable: FlowVariable{Name: "f"}, Kind: LoadName, Span: after},
		}},
	}}
	for _, tc := range []struct {
		name         string
		steps, limit int
		want         error
	}{
		{"complete", 100, 2, nil}, {"evidence", 100, 1, ErrEvidenceLimit}, {"steps", 1, 2, &LimitError{Resource: "TypeSteps"}}, {"cancel", 100, 2, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.want == context.Canceled {
				cancel()
			}
			g := NewGraph(BuildScope{}, Limits{TypeSteps: tc.steps})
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
