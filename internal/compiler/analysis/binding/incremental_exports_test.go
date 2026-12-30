package binding

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"gonum.org/v1/gonum/graph/simple"
	"gonum.org/v1/gonum/graph/topo"
)

func exportGraph(t *testing.T, rules []ir.ExportRule, prior *ir.ExportSolution) *ir.Graph {
	t.Helper()
	g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
	g.Preparation.Incremental.Exports = prior
	for _, r := range rules {
		if err := g.AddExport(r, len(rules)); err != nil {
			t.Fatal(err)
		}
	}
	return g
}

// +case=A cycle loses its last concrete source, then regains two. A named
// export shadows both even when it has only an unavailable boundary.
// +link=component://docs/resource.md#跨批次复用导出绑定
func TestIncrementalExports(t *testing.T) {
	key := func(p string) ir.ExportKey { return ir.ExportKey{Path: p, Name: "run"} }
	star := func(p string) ir.ExportKey { return ir.ExportKey{Path: p, Wildcard: true} }
	local := func(p string) ir.ExportRule {
		return ir.ExportRule{Key: key(p), Declaration: ir.DeclarationRef(p, 0), Space: ir.ValueSpace | ir.TypeSpace}
	}
	route := func(to, from string) ir.ExportRule {
		return ir.ExportRule{Key: star(to), From: star(from), Confidence: ir.Exact}
	}
	prior := new(ir.ExportSolution)
	var stable []ir.BindingTarget
	check := func(rules ...ir.ExportRule) ir.ExportBinding {
		t.Helper()
		cold := exportGraph(t, rules, nil)
		if err := LinkExports(t.Context(), cold, 100); err != nil {
			t.Fatal(err)
		}
		cost := 100 - cold.Remaining(100)
		g := exportGraph(t, rules, prior)
		if err := LinkExports(t.Context(), g, cost); err != nil {
			t.Fatal(err)
		}
		if g.Remaining(cost) != 0 || !reflect.DeepEqual(g.Index.Exports, cold.Index.Exports) {
			t.Fatalf("different incremental exports or budget for %v: got %+v want %+v", rules, g.Index.Exports, cold.Index.Exports)
		}
		if len(rules) > 0 {
			next := g.Index.Exports[key("stable")].Values
			if stable != nil && &stable[0] != &next[0] {
				t.Fatal("unrelated binding rebuilt")
			}
			stable = next
		}
		if api := g.Index.Exports[key("api")]; api != nil {
			return *api
		}
		return ir.ExportBinding{}
	}
	base := []ir.ExportRule{local("stable"), route("api", "mid"), route("mid", "api"), route("mid", "a")}
	first := check(append(slices.Clone(base), local("a"))...)
	if len(first.Values) != 1 || first.Values[0].Confidence != ir.Exact {
		t.Fatal(first)
	}
	if stale := check(base...); len(stale.Values) != 0 {
		t.Fatal(stale)
	}
	both := append(slices.Clone(base), local("a"), local("b"), route("mid", "b"))
	ambiguous := check(both...)
	if len(ambiguous.Values) != 2 || ambiguous.Values[0].Confidence != ir.Constrained {
		t.Fatal(ambiguous)
	}
	both[4], both[5] = both[5], both[4]
	if got := check(both...); got.Values[0].Ref.Path != "b" {
		t.Fatal(got)
	}
	shadow := ir.ExportRule{Key: key("api"), Boundary: ir.ExportUnavailable}
	if got := check(append(slices.Clone(both), shadow)...); len(got.Values) != 0 || got.Boundary != ir.ExportUnavailable {
		t.Fatal(got)
	}
	typed := slices.Clone(base)
	typed[3].TypeOnly = true
	if got := check(append(typed, local("a"))...); len(got.Types) != 1 || len(got.Values) != 0 || len(got.QueriedValues) != 1 {
		t.Fatal(got)
	}
	if got := check(append(slices.Clone(base), local("a"))...); len(got.Values) != 1 || got.Values[0].Confidence != ir.Exact {
		t.Fatal(got)
	}
	if first.Values[0].Confidence != ir.Exact || ambiguous.Values[0].Ref.Path != "a" {
		t.Fatal("prior result mutated")
	}
	check()
	if len(prior.Bindings) != 0 || len(prior.Rules) != 0 || len(prior.Proofs) != 0 {
		t.Fatal("empty export set retained stale facts")
	}
}

// +case=Check every directed topology on three documents, including cycles
// and disconnected paths. A changed source invalidates all its users. The
// solve also needs every upstream input of those users, but no siblings.
// +link=component://docs/resource.md#跨批次复用导出绑定
func TestExportPlanReachability(t *testing.T) {
	names := []string{"a", "b", "c"}
	arcs := [][2]int64{{0, 1}, {0, 2}, {1, 0}, {1, 2}, {2, 0}, {2, 1}}
	for mask := range 1 << len(arcs) {
		graph := simple.NewDirectedGraph()
		var rules []ir.ExportRule
		for i, p := range names {
			graph.AddNode(simple.Node(i))
			rules = append(rules, ir.ExportRule{Key: ir.ExportKey{Path: p, Name: "run"}, Declaration: ir.DeclarationRef(p, 0), Space: ir.ValueSpace})
		}
		for i, arc := range arcs {
			if mask&(1<<i) == 0 {
				continue
			}
			from, to := arc[0], arc[1]
			graph.SetEdge(graph.NewEdge(graph.Node(from), graph.Node(to)))
			rules = append(rules, ir.ExportRule{Key: rules[to].Key, From: rules[from].Key, Confidence: ir.Exact})
		}
		reaches := func(i, j int) bool { return topo.PathExistsIn(graph, graph.Node(int64(i)), graph.Node(int64(j))) }
		for seed := range names {
			next := slices.Clone(rules)
			next[seed].TypeOnly = true
			plan, err := planExports(t.Context(), rules, next)
			if err != nil {
				t.Fatal(err)
			}
			for i, path := range names {
				needed := false
				for j := range names {
					if reaches(seed, j) && reaches(i, j) {
						needed = true
						break
					}
				}
				if plan[path].changed != reaches(seed, i) || plan[path].needed != needed {
					t.Fatalf("routes=%06b seed=%s path=%s changed=%v needed=%v", mask, names[seed], path, plan[path].changed, plan[path].needed)
				}
			}
		}
	}
}

func TestExportReuseBudget(t *testing.T) {
	a := ir.ExportRule{Key: ir.ExportKey{Path: "a", Name: "x"}, Item: ir.ExportItemRef("a", 0)}
	b := ir.ExportRule{Key: ir.ExportKey{Path: "b", Name: "x"}, Item: ir.ExportItemRef("b", 0)}
	state := new(ir.ExportSolution)
	initial := exportGraph(t, []ir.ExportRule{a}, state)
	if err := LinkExports(t.Context(), initial, 2); err != nil {
		t.Fatal(err)
	}
	for _, rules := range [][]ir.ExportRule{{a}, {a, b}} {
		cost := 2 * len(rules)
		g := exportGraph(t, rules, state)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := LinkExports(ctx, g, cost); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := LinkExports(t.Context(), g, cost-1); !errors.Is(err, ir.ErrEvidenceLimit) {
			t.Fatal(err)
		}
		if g.Index.Exports != nil || !reflect.DeepEqual(state.Bindings, initial.Index.Exports) || len(state.Rules) != 1 {
			t.Fatal("failed solve committed partial results")
		}
		if err := LinkExports(t.Context(), g, cost); err != nil || g.Remaining(cost) != 0 {
			t.Fatal(err)
		}
	}
}

// Eight growing prefixes of independent leaf → bridge → API chains.
// Each leaf contributes a declaration and a value proof at all three sites.
func BenchmarkLinkExports(b *testing.B) {
	var rules []ir.ExportRule
	var batches [][]ir.ExportRule
	for i := range 256 {
		key := func(path string) ir.ExportKey { return ir.ExportKey{Path: fmt.Sprintf("%s%d", path, i), Name: "run"} }
		leaf, bridge, api := key("leaf"), key("bridge"), key("api")
		rules = append(rules, ir.ExportRule{Key: leaf, Declaration: ir.DeclarationRef(leaf.Path, 0), Space: ir.ValueSpace},
			ir.ExportRule{Key: bridge, From: leaf, Confidence: ir.Exact}, ir.ExportRule{Key: api, From: bridge, Confidence: ir.Exact})
		if (i+1)%32 == 0 {
			batches = append(batches, rules)
		}
	}
	for _, reuse := range []bool{false, true} {
		b.Run(fmt.Sprintf("reuse=%t", reuse), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var state *ir.ExportSolution
				if reuse {
					state = new(ir.ExportSolution)
				}
				for _, prefix := range batches {
					g := ir.NewGraph(ir.AnalysisScope{}, ir.Limits{})
					g.Preparation.Incremental.Exports = state
					g.Preparation.ExportRules = prefix
					if err := LinkExports(b.Context(), g, 2*len(prefix)); err != nil {
						b.Fatal(err)
					}
				}
			}
			// Measure actual fixed-point work separately from the logical
			// evidence budget, which is identical in both modes.
			var previous []ir.ExportRule
			var solved int
			for _, prefix := range batches {
				var plan exportPlan
				if reuse && previous != nil {
					var err error
					plan, err = planExports(b.Context(), previous, prefix)
					if err != nil {
						b.Fatal(err)
					}
				}
				closure, err := solveExports(b.Context(), prefix, plan, 2*len(prefix))
				if err != nil {
					b.Fatal(err)
				}
				solved += len(closure.order)
				previous = prefix
			}
			b.ReportMetric(float64(solved), "proofs/op")
		})
	}
}
