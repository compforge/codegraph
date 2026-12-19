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

// +case=Reusing an immutable list avoids a second scan. The other path
// can still make the binding incomplete, even with identical sites.
// +link=component://docs/analysis.md#到达定义
func TestSharedDefinitionsAtJoin(t *testing.T) {
	g := ir.NewGraph(ir.BuildScope{}, ir.Limits{FlowSteps: 1})
	x := ir.FlowVariable{Name: "x"}
	sites := []ir.Span{{Start: 1, End: 2}}
	left := definitionState{x: {Sites: sites}}
	right := definitionState{x: {Sites: sites, MayBeUnbound: true}}
	changed, err := left.join(right, g)
	if err != nil || !changed || !left[x].MayBeUnbound || !slices.Equal(left[x].Sites, sites) {
		t.Fatalf("shared join: %v, %v", left, err)
	}
	right[x] = ir.DefinitionSet{Sites: []ir.Span{{Start: 3, End: 4}}}
	var limit *ir.LimitError
	if _, err := left.join(right, g); !errors.As(err, &limit) || limit.Resource != "FlowSteps" {
		t.Fatalf("distinct sites must consume budget: %v", err)
	}
}

// +case=The same root load can demand a written key and an untouched key.
// A bounded reverse walk cannot return a partial set of sources.
// +link=component://docs/analysis.md#成员值流
func TestMemberSources(t *testing.T) {
	const path = "file"
	var cfg ir.ControlFlow
	x := ir.FlowVariable{Name: "x"}
	entry := cfg.Entry()
	cfg.Access(entry, x, ir.Span{Start: 1, End: 2}, ir.StoreName)
	yes, no := cfg.Split(entry, ir.Span{}, nil, true)
	write := ir.Span{Start: 3, End: 8}
	rhs := ir.Span{Start: 9, End: 10}
	cfg.Access(yes, x, write, ir.StoreMember)
	cfg.Exit = cfg.Join(yes, no)
	at := ir.ExpressionKey{Path: path, Span: ir.Span{Start: 11, End: 12}}
	cfg.Access(cfg.Exit, x, at.Span, ir.LoadName)
	values := &ir.ValueFlow{MemberWrites: map[ir.Span]ir.MemberWrite{write: {Name: "row"}}, WriteSources: map[ir.Span]ir.Span{write: rhs}}
	g := ir.NewGraph(ir.BuildScope{Files: map[string]ir.Facts{path: {Path: path, Values: values}}}, ir.Limits{FlowSteps: 200})
	g.Flow[path] = cfg
	if err := FindReachingDefinitions(t.Context(), g, []string{path}, 100); err != nil {
		t.Fatal(err)
	}
	if err := FindMemberFlow(t.Context(), g, []string{path}, 100); err != nil {
		t.Fatal(err)
	}
	got, err := MemberSources(g, at, "row")
	if err != nil || got == nil || !got.Initial || !slices.Equal(got.Sites, []ir.Span{rhs}) {
		t.Fatalf("joined field: %+v, %v", got, err)
	}
	if got, err := MemberSources(g, at, "other"); err != nil || got != nil {
		t.Fatalf("unrelated write: %+v, %v", got, err)
	}
	if err := g.ChargeFlow(200 - g.FlowSteps - 1); err != nil {
		t.Fatal(err)
	}
	var limit *ir.LimitError
	if got, err := MemberSources(g, at, "row"); got != nil || !errors.As(err, &limit) || limit.Resource != "FlowSteps" {
		t.Fatalf("budget: %+v, %v", got, err)
	}
}

// +case=Block-local reads survive sparse propagation. A capture can consume
// an incoming definition without connecting the two bodies' control flow.
// +link=component://docs/analysis.md#闭包捕获
func TestCaptureDefinitions(t *testing.T) {
	const path = "file"
	var cfg ir.ControlFlow
	x := ir.FlowVariable{Name: "x", Scope: 1}
	y := ir.FlowVariable{Name: "y", Scope: 1}
	write := ir.Span{Start: 1, End: 2}
	rhs := ir.Span{Start: 3, End: 4}
	local := ir.Span{Start: 5, End: 6}
	read := ir.Span{Start: 7, End: 8}
	deferred := ir.Span{Start: 9, End: 10}
	entry := cfg.Entry()
	cfg.Access(entry, x, write, ir.StoreName)
	cfg.Access(entry, y, local, ir.StoreName)
	cfg.Access(entry, y, read, ir.LoadName)
	cfg.Exit = cfg.Next(entry)
	cfg.Access(cfg.Exit, x, deferred, ir.CaptureName)
	cfg.Access(cfg.Entry(), x, deferred, ir.LoadName)
	values := &ir.ValueFlow{WriteSources: map[ir.Span]ir.Span{write: rhs}}
	scope := ir.BuildScope{Files: map[string]ir.Facts{path: {Path: path, Values: values}}}
	g := ir.NewGraph(scope, ir.Limits{FlowSteps: 200})
	g.Flow[path] = cfg
	if err := FindReachingDefinitions(t.Context(), g, []string{path}, 2); err != nil {
		t.Fatal(err)
	}
	if got := g.ValueSources(ir.SourceLocation{Path: path, Span: deferred}); !slices.Equal(got, []ir.Span{rhs}) {
		t.Fatalf("captured sources = %v", got)
	}
	if got := g.Index.Reaching[path].Uses[read]; got.MayBeUnbound || !slices.Equal(got.Sites, []ir.Span{local}) {
		t.Fatalf("local definitions = %+v", got)
	}
	// Exhaust the budget on the final stability check.
	bounded := ir.NewGraph(scope, ir.Limits{FlowSteps: g.FlowSteps - 1})
	bounded.Flow[path] = cfg
	var limit *ir.LimitError
	err := FindReachingDefinitions(t.Context(), bounded, []string{path}, 2)
	if !errors.As(err, &limit) || limit.Resource != "FlowSteps" || len(bounded.Index.Reaching) != 0 {
		t.Fatalf("partial capture on exhaustion: %v, %v", err, bounded.Index.Reaching)
	}
	exposed, err := exposedReads(g, cfg)
	if err != nil || !exposed[x] || exposed[y] {
		t.Fatalf("exposed reads = %v, %v", exposed, err)
	}
}

// +case=An immutable capture with no member writes must not trigger a
// continuation walk just because a different object has a store.
// +link=component://docs/analysis.md#闭包捕获
func TestSparseMemberCaptures(t *testing.T) {
	const path = "file"
	var cfg ir.ControlFlow
	x := ir.FlowVariable{Name: "x", Scope: 1}
	y := ir.FlowVariable{Name: "y", Scope: 1}
	entry := cfg.Entry()
	def := ir.Span{Start: 1, End: 2}
	cfg.Access(entry, x, def, ir.StoreName)
	store := ir.Span{Start: 3, End: 8}
	cfg.Access(entry, y, store, ir.StoreMember)
	for i := 0; i < 32; i++ {
		read := ir.Span{Start: 10 + i, End: 11 + i}
		cfg.Access(entry, x, read, ir.CaptureName)
		cfg.Access(cfg.Entry(), x, read, ir.LoadName)
	}
	cfg.Exit = entry
	v := &ir.ValueFlow{MemberWrites: map[ir.Span]ir.MemberWrite{store: {Name: "row"}}}
	g := ir.NewGraph(ir.BuildScope{Files: map[string]ir.Facts{path: {Path: path, Values: v}}}, ir.Limits{FlowSteps: 400})
	g.Flow[path] = cfg
	if err := FindReachingDefinitions(t.Context(), g, []string{path}, 100); err != nil {
		t.Fatal(err)
	}
	if err := FindMemberFlow(t.Context(), g, []string{path}, 100); err != nil {
		t.Fatal(err)
	}
	defs := g.Index.Reaching[path]
	if len(defs.Creations) != 32 || len(defs.Members.Loads) != 0 || defs.Members.Groups[y] == nil {
		t.Fatalf("unexpected capture demand: %+v", defs)
	}
}
