package modulecall

import (
	"context"
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Checking selections with different union sizes must reject the
// same charge even when the limit is reached between two sites.
// +link=component://docs/ir/README.md#恢复依赖分析
func TestClassChangeSelectionBudget(t *testing.T) {
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 1})
	for i, at := range []ir.SourceLocation{
		{Path: "b.js", Span: Span{Start: 1, End: 2}},
		{Path: "a.js", Span: Span{Start: 2, End: 3}},
		{Path: "a.js", Span: Span{Start: 1, End: 3}},
		{Path: "a.js", Span: Span{Start: 1, End: 2}},
	} {
		g.Selections[at] = ir.Selection{Parts: make([]ir.Selection, 4-i)}
	}
	r := NewResolver(t.Context(), g)
	err := r.indexClassChanges(map[string]map[classWrite]bool{
		"save": {{class: ir.DeclarationRef("a.js", 0)}: true},
	})
	want := ir.LimitError{Resource: "FlowSteps", Used: 1, Adding: 2, Limit: 1}
	var got *ir.LimitError
	if !errors.As(err, &got) || *got != want {
		t.Fatalf("got %v, want %v", err, &want)
	}
}

// +case=Only a complete index is reusable. Rebuilding it consumes work again.
// +link=component://docs/resource.md#计算与释放契约
func TestWriteIndexLifetime(t *testing.T) {
	root, site := Span{End: 1}, Span{Start: 2, End: 3}
	v := &ir.ValueFlow{
		MemberWrites: map[Span]ir.MemberStore{site: {}},
		MemberRoots:  map[Span]Span{site: root},
		Values:       map[Span]ir.ValueExpr{site: {Name: "save"}},
	}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": {Values: v}}), ir.Limits{FlowSteps: 2})
	w := NewWriteIndex(g, []string{"a"})
	key := mutation{ir.SourceLocation{Path: "a", Span: root}, "save"}
	for i := 1; i <= 2; i++ {
		if err := w.Analyze(t.Context()); err != nil || !w.facts.local[key] {
			t.Fatal("missing write", err)
		}
		first := w.facts
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := w.Analyze(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := w.Analyze(t.Context()); err != nil || w.facts != first || g.FlowSteps != i {
			t.Fatal("did not reuse index", err, g.FlowSteps)
		}
		w.Release()
		w.Release()
		if w.facts != nil {
			t.Fatal("retained resolver after release")
		}
	}
	var limit *ir.LimitError
	if err := w.Analyze(t.Context()); !errors.As(err, &limit) || w.facts != nil {
		t.Fatal("published partial write index", err)
	}
}

// +case=Canceling the first execution cannot poison the next reader of
// the cached writes. Each reader still observes its own cancellation.
// +link=component://docs/resource.md#计算与释放契约
func TestWriteIndexReaderContext(t *testing.T) {
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{"a": {Values: &ir.ValueFlow{}}}), ir.Limits{})
	w := NewWriteIndex(g, []string{"a"})
	defer w.Release()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := w.Analyze(ctx); err != nil {
		t.Fatal(err)
	}
	old := w.Resolver(ctx)
	cancel()
	if err := w.Analyze(t.Context()); err != nil {
		t.Fatal(err)
	}
	at := ir.SourceLocation{Path: "a", Span: Span{End: 1}}
	for _, tc := range []struct {
		reader *Resolver
		want   error
	}{{old, context.Canceled}, {w.Resolver(t.Context()), nil}} {
		if _, err := tc.reader.CopiedField("a", at.Span, "field", Span{End: 2}); !errors.Is(err, tc.want) {
			t.Fatalf("copied field: %v", err)
		}
		if _, err := tc.reader.Candidates(at); !errors.Is(err, tc.want) {
			t.Fatalf("callback: %v", err)
		}
	}
}
