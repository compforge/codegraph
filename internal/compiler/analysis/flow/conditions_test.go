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
	guard := ir.Guard{Variable: x, InstanceTest: ir.InstanceTest{Target: &ir.Type{Intrinsic: ir.String}}}
	yes, no := cfg.Split(cfg.Entry(), ir.Span{}, &guard, true)
	load := func(at, pos int) { cfg.Access(at, x, ir.Span{Start: pos, End: pos + 1}, ir.LoadName) }
	load(yes, 1)
	load(no, 2)
	cfg.Access(yes, x, ir.Span{}, ir.StoreName)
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
			g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: tc.budget})
			g.Preparation.GuardFlows["app"] = cfg
			err := FindConditions(ctx, g, []string{"app"}, tc.limit)
			if _, ok := tc.want.(*ir.LimitError); ok {
				var limit *ir.LimitError
				if !errors.As(err, &limit) || limit.Resource != "FlowSteps" {
					t.Fatalf("unexpected limit: %v", err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want %v", err, tc.want)
			}
			cond := g.Preparation.Conditions["app"]
			if tc.want != nil {
				if cond != nil || g.ProofCount() != 0 {
					t.Fatal("published partial conditions")
				}
				return
			}
			left, right := cond[ir.Span{Start: 1, End: 2}], cond[ir.Span{Start: 2, End: 3}]
			if len(cond) != 2 || len(left) != 1 || len(right) != 1 ||
				left[0].Target != guard.Target || right[0].Target != guard.Target || !left[0].Positive || right[0].Positive || g.ProofCount() != 2 {
				t.Fatalf("conditions: %+v", cond)
			}
		})
	}
}

// +case=Two different sites can test the same class. A join keeps only
// common signed facts without changing the stronger incoming path.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestInstanceJoin(t *testing.T) {
	x := ir.FlowVariable{Name: "value"}
	class := func(i int, confidence ir.Confidence) *ir.Type {
		return &ir.Type{Symbol: ir.SymbolID{Anchor: ir.DeclarationRef("model.py", i)}, Confidence: confidence}
	}
	strong := ir.InstanceTest{Positive: true, Target: class(0, ir.Exact)}
	weak := ir.InstanceTest{Positive: true, Target: class(0, ir.Constrained)}
	other := ir.InstanceTest{Positive: true, Target: class(1, ir.Exact)}
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	left, right := conditionState{x: {strong, other}}, conditionState{x: {weak}}
	before := left[x]
	for _, want := range []bool{true, false} {
		changed, err := left.join(right, g)
		if err != nil || changed != want || len(left[x]) != 1 || left[x][0] != weak || before[0] != strong || len(before) != 2 {
			t.Fatalf("join: %v %v %v", left, changed, err)
		}
	}
	limited := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 1})
	var limit *ir.LimitError
	if _, err := left.join(right, limited); !errors.As(err, &limit) || limit.Resource != "FlowSteps" || left[x][0] != weak {
		t.Fatal(err, left)
	}
	weak.Positive = false
	if changed, err := left.join(conditionState{x: {weak}}, g); err != nil || !changed || len(left) != 0 {
		t.Fatal(err, left)
	}
}

// +case=Unbound operands add no fact. Repeated bound tests do not duplicate
// a condition, and extending a branch leaves the original snapshot intact.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestInstanceAssumptions(t *testing.T) {
	env := conditionState{}
	guard := ir.Guard{Variable: ir.FlowVariable{Name: "x"}}
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	if err := env.assume(&guard, g); err != nil || len(env) != 0 {
		t.Fatal(err, env)
	}
	guard.Target = &ir.Type{Intrinsic: ir.String}
	for range 2 {
		if err := env.assume(&guard, g); err != nil {
			t.Fatal(err)
		}
	}
	prev := env[guard.Variable]
	guard.Target = &ir.Type{Intrinsic: ir.Number}
	if err := env.assume(&guard, g); err != nil || len(env[guard.Variable]) != 2 || len(prev) != 1 || prev[0].Target.Intrinsic != ir.String {
		t.Fatal(err, env, prev)
	}
}

// +case=A guard in one function does not make independent bodies inputs
// to condition solving. Release the blocks without modifying the original CFG.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestGuardedEntries(t *testing.T) {
	x := ir.FlowVariable{Name: "value"}
	var cfg ir.ControlFlow
	addPlain := func() {
		at := cfg.Entry()
		for i := 0; i < 50; i++ {
			at = cfg.Next(at)
		}
	}
	addPlain()
	guard := ir.Guard{Variable: x, InstanceTest: ir.InstanceTest{Target: &ir.Type{Intrinsic: ir.String}}}
	yes, _ := cfg.Split(cfg.Entry(), ir.Span{}, &guard, true)
	site := ir.Span{Start: 1, End: 2}
	cfg.Access(yes, x, site, ir.LoadName)
	addPlain()
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{FlowSteps: 20})
	g.Preparation.GuardFlows["app"] = cfg
	if err := FindConditions(t.Context(), g, []string{"app"}, 10); err != nil {
		t.Fatal(err)
	}
	conditions := g.Preparation.Conditions["app"][site]
	if len(conditions) != 1 || conditions[0].Target != guard.Target || !conditions[0].Positive || len(cfg.Entries) != 3 || g.Preparation.GuardFlows["app"].Blocks != nil {
		t.Fatal(conditions, g.Preparation.GuardFlows["app"].Entries)
	}
}
