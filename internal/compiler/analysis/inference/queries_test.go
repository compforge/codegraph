package inference

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Only the selector feeding the call is needed at O1. A resolver
// can request that operand without promoting it to a standalone use.
// +link=component://docs/extension/README.md
func TestMemberQueries(t *testing.T) {
	const path = "app/main"
	// p.item.save() and p.note
	p, item, save, note := ir.Span{Start: 0, End: 1}, ir.Span{Start: 2, End: 6}, ir.Span{Start: 7, End: 11}, ir.Span{Start: 20, End: 24}
	receiver := ir.Span{Start: 0, End: 6}
	f := ir.Facts{Path: path, References: []ir.Reference{
		{Name: "item", Span: item}, {Name: "save", Span: save, Kind: ir.CallTargetUse}, {Name: "note", Span: note},
	}, MemberReceivers: map[ir.Span]ir.Span{item: p, save: receiver, note: p},
		Values: &ir.ValueFlow{Values: map[ir.Span]ir.ValueExpr{receiver: {Op: ir.MemberValue, Selector: item, Input: p}}}}
	for _, tc := range []struct {
		name             string
		demand, operands bool
		want             []string
	}{
		{"O1", true, false, []string{"save"}},
		{"O1 with intermediate proof", true, true, []string{"save", "item"}},
		{"O2", false, true, []string{"item", "save", "note"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{path: f}), ir.Limits{})
			g.Plan.DemandDriven = tc.demand
			g.Preparation.MemberUses[path] = []int{0, 1, 2}
			var names []string
			run := QueryMembers(extension.MemberResolver{
				NeedsOperands: func(pkg.Component) bool { return tc.operands },
				Resolve: func(_ context.Context, _ *ir.Graph, q extension.MemberQuery, _ int) error {
					for _, site := range q.Sites {
						names = append(names, site.Name)
						if site.Name == "save" && q.PropertyUses[site] != ir.CallTargetUse {
							t.Fatal("callee query lost the distinction between a reference and dispatch")
						}
						standalone := q.PropertyUses[site] == pkg.Reads
						if site.Name == "item" && standalone == tc.demand {
							t.Fatal("operand and standalone read must stay distinct")
						}
					}
					return nil
				},
			})
			if err := run(t.Context(), g, []string{path}, 12); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(names, tc.want) || g.Preparation.OmittedMemberReads[path][0] != tc.demand {
				t.Fatalf("requested %v, omitted %v", names, g.Preparation.OmittedMemberReads)
			}
		})
	}
}

// +case=Batch only missing proofs by component. A failed resolver stops the next batch.
func TestMemberQueryScope(t *testing.T) {
	paths := []string{"a/one", "a/two", "b/one"}
	files := map[string]ir.Facts{}
	token, recv := ir.Span{Start: 2, End: 3}, ir.Span{Start: 0, End: 1}
	for _, path := range paths {
		files[path] = ir.Facts{Path: path, References: []ir.Reference{{Span: token, Name: "x"}}, MemberReceivers: map[ir.Span]ir.Span{token: recv}}
	}
	scope := ir.NewAnalysisScope(files)
	scope.Resolution.Components = map[string]pkg.Component{"a": {Root: "a"}, "b": {Root: "b"}}
	g := ir.NewGraph(scope, ir.Limits{})
	for _, path := range paths {
		g.Preparation.MemberUses[path] = []int{0}
	}
	g.Selections[ir.SourceLocation{Path: paths[0], Span: token}] = ir.Selection{Known: true}
	g.Values.Record(ir.ExpressionKey{Path: paths[1], Span: recv}, ir.Value{Types: ir.TypeSet{{Intrinsic: ir.Unknown}}})
	failed := errors.New("resolver failed")
	for _, result := range []error{nil, failed} {
		var roots []string
		run := QueryMembers(extension.MemberResolver{Resolve: func(_ context.Context, _ *ir.Graph, q extension.MemberQuery, limit int) error {
			roots = append(roots, q.Component.Root)
			if limit != 23 || !slices.Equal(q.Sources, paths) {
				t.Fatal("lost unit scope or budget")
			}
			if q.Component.Root == "a" {
				if len(q.Sites) != 0 || !slices.Equal(q.Paths, paths[:2]) {
					t.Fatalf("redundant query %+v", q)
				}
			} else if len(q.Sites) != 1 || q.Sites[0].Path != paths[2] {
				t.Fatalf("unexpected query %+v", q)
			}
			return result
		}})
		if err := run(t.Context(), g, paths, 23); !errors.Is(err, result) {
			t.Fatal(err)
		}
		want := []string{"a", "b"}
		if result != nil {
			want = want[:1]
		}
		if !slices.Equal(roots, want) {
			t.Fatal(roots)
		}
	}
}
