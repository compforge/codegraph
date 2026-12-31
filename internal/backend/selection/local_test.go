package selection

import (
	"context"
	"errors"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Selection charges every declaration under either locality policy,
// and every local examined for folding, even if captured or parentless.
// +link=component://docs/admission.md#局部绑定与依赖归属
func TestLocalAdmissionSteps(t *testing.T) {
	const path = "app.ts"
	layout := ir.NewScopeFacts(100)
	anonymous := layout.AddScope(ir.Span{End: 10}, 0, "function")
	f := ir.Facts{Path: path, Lexical: layout.BeginAnalysis(), Declarations: []ir.Declaration{
		{Kind: "function", Name: "run", Parent: -1},
		{Kind: "variable", Name: "temp", Parent: 0},
		{Kind: "constant", Name: "anon", Parent: -1},
		{Kind: "property", Name: "handler", Callable: true, Parent: -1},
		{Kind: "constant", Name: "captured", Parent: 0},
		{Kind: "variable", Name: "nested", Parent: 3},
	}}
	f.Lexical.Add(ir.Binding{Name: "anon", Target: 2, Scope: anonymous})
	x := ir.NewSources(ir.NewAnalysisScope(map[string]ir.Facts{path: f})).Index
	if err := x.DeclareSources(t.Context(), []string{path}); err != nil {
		t.Fatal(err)
	}
	ref := func(i int) ir.Ref { return ir.DeclarationRef(path, i) }
	x.Add(ir.Edge{Edge: ref(3).To(ref(4)), RelationKind: pkg.Captures})
	// Eight entities including the root directory, six declarations, four locals and seven relations.
	// The capture takes two propagation steps under either bridge policy.
	for _, tc := range []struct {
		name   string
		policy Policy
		steps  int
	}{
		{"all", Policy{}, 8},
		{"globals", Policy{GlobalVariablesOnly: true}, 14},
		{"bridges", Policy{IncludeDependencyBridges: true}, 30},
		{"fold", Policy{GlobalVariablesOnly: true, IncludeDependencyBridges: true, NodeKinds: []pkg.NodeKind{pkg.Function}}, 34},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view, err := (&ir.Result{Index: x}).EmitIndex(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			result := New(view, tc.policy, tc.steps)
			err = result.Analyze(t.Context())
			if err != nil || result.Report.Steps != tc.steps {
				t.Fatal(result.Report, err)
			}
			limited := New(view, tc.policy, tc.steps-1)
			err = limited.Analyze(t.Context())
			var budget *pkg.BuildBudgetError
			if !errors.As(err, &budget) || budget.Resource != "SelectionSteps" || budget.Used != tc.steps-1 || budget.Adding != 1 {
				t.Fatal(err)
			}
			if limited.selected != nil || limited.owners != nil || limited.Report != (analysis.SelectionReport{}) {
				t.Fatal("published incomplete selection")
			}
			if result.Source(ref(2)) != ref(2) || result.Source(ref(4)) != ref(4) {
				t.Fatal("folded an anonymous or captured local")
			}
			if tc.policy.GlobalVariablesOnly && tc.policy.IncludeDependencyBridges {
				if result.Source(ref(1)) != ref(0) || result.Source(ref(5)) != ref(3) || result.selected[ref(3)] != bridgeSelection || result.selected[ref(4)] != bridgeSelection {
					t.Fatal(result)
				}
			} else if result.Source(ref(1)) != ref(1) || result.Source(ref(5)) != ref(5) {
				t.Fatal("unexpected owner")
			}
		})
	}
}

// +case=An empty selection is complete, reusable and safe to rebuild.
// +link=component://docs/resource.md#计算与释放契约
func TestPlanLifetime(t *testing.T) {
	view, err := (&ir.Result{Index: ir.NewIndex(nil)}).EmitIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	plan := New(view, Policy{}, 0)
	if err := plan.Analyze(t.Context()); err != nil || plan.selected == nil {
		t.Fatal("empty selection", err)
	}
	report := plan.Report
	if err := plan.Analyze(t.Context()); err != nil || plan.Report != report {
		t.Fatal("repeated selection", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := plan.Analyze(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	plan.Release()
	plan.Release()
	if plan.selected != nil || plan.owners != nil || plan.Report != (analysis.SelectionReport{}) {
		t.Fatal("released plan retained selection")
	}
	if err := plan.Analyze(t.Context()); err != nil || plan.selected == nil {
		t.Fatal("rebuild", err)
	}
}
