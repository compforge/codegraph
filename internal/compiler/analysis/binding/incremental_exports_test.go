package binding

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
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
		if g.Remaining(cost) != 0 || !reflect.DeepEqual(g.Exports, cold.Exports) {
			t.Fatalf("different incremental exports or budget for %v: got %+v want %+v", rules, g.Exports, cold.Exports)
		}
		if len(rules) > 0 {
			next := g.Exports[key("stable")].Values
			if stable != nil && &stable[0] != &next[0] {
				t.Fatal("unrelated binding rebuilt")
			}
			stable = next
		}
		if api := g.Exports[key("api")]; api != nil {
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
	// The previous wildcard introduced api.run without a named rule.
	// Removing the wildcard must also remove that implicit binding.
	check(local("stable"), local("a"))
	if prior.Bindings[key("api")] != nil {
		t.Fatal("removed wildcard left a named export")
	}
	check()
	if len(prior.Bindings) != 0 || len(prior.Rules) != 0 || prior.Proofs != 0 {
		t.Fatal("empty export set retained stale facts")
	}
}

// +case=Check every directed topology on three names, including cycles
// and disconnected paths. A changed source invalidates all its users. The
// solve also needs every upstream input of those users, but no siblings.
// +link=component://docs/resource.md#跨批次复用导出绑定
func TestExportPlanReachability(t *testing.T) {
	names := []string{"a", "b", "c"}
	arcs := [][2]int{{0, 1}, {0, 2}, {1, 0}, {1, 2}, {2, 0}, {2, 1}}
	for mask := range 1 << len(arcs) {
		var direct [3][3]bool
		var rules []ir.ExportRule
		for i, name := range names {
			rules = append(rules, ir.ExportRule{Key: ir.ExportKey{Path: "model", Name: name}, Declaration: ir.DeclarationRef("model", i), Space: ir.ValueSpace})
		}
		for i, arc := range arcs {
			if mask&(1<<i) == 0 {
				continue
			}
			from, to := arc[0], arc[1]
			direct[from][to] = true
			rules = append(rules, ir.ExportRule{Key: rules[to].Key, From: rules[from].Key, Confidence: ir.Exact})
		}
		// A simple path on three names has at most two hops.
		reaches := func(i, j int) bool {
			if i == j || direct[i][j] {
				return true
			}
			for k := range names {
				if direct[i][k] && direct[k][j] {
					return true
				}
			}
			return false
		}
		for seed := range names {
			next := slices.Clone(rules)
			next[seed].TypeOnly = true
			plan, err := planExports(t.Context(), rules, next)
			if err != nil {
				t.Fatal(err)
			}
			for i, name := range names {
				needed := false
				for j := range names {
					if reaches(seed, j) && reaches(i, j) {
						needed = true
						break
					}
				}
				unit := plan.unit(rules[i].Key)
				if unit.changed != reaches(seed, i) || unit.needed != needed {
					t.Fatalf("routes=%06b seed=%s name=%s changed=%v needed=%v", mask, names[seed], name, unit.changed, unit.needed)
				}
			}
		}
	}
}

// +case=Two names share a source and a forwarding document. Only the
// changed name and its re-exports lose their previously solved bindings.
// +link=component://docs/resource.md#跨批次复用导出绑定
func TestNamedExportInvalidation(t *testing.T) {
	user := ir.ExportKey{Path: "model", Name: "User"}
	order := ir.ExportKey{Path: "model", Name: "Order"}
	account := ir.ExportKey{Path: "api", Name: "Account"}
	purchase := ir.ExportKey{Path: "api", Name: "Purchase"}
	base := []ir.ExportRule{
		{Key: order, Declaration: ir.DeclarationRef("model", 0), Space: ir.ValueSpace},
		{Key: purchase, From: order, Confidence: ir.Exact},
		{Key: account, From: user, Confidence: ir.Exact},
	}
	first := ir.ExportRule{Key: user, Declaration: ir.DeclarationRef("model", 1), Space: ir.TypeSpace}
	second := ir.ExportRule{Key: user, Declaration: ir.DeclarationRef("model", 2), Space: ir.TypeSpace}
	state := new(ir.ExportSolution)
	for _, sources := range [][]ir.ExportRule{nil, {first}, {first, second}, {second, first}, {second}, nil} {
		rules := append(slices.Clone(base), sources...)
		cold := exportGraph(t, rules, nil)
		if err := LinkExports(t.Context(), cold, 100); err != nil {
			t.Fatal(err)
		}
		previous := state.Bindings
		g := exportGraph(t, rules, state)
		budget := 100 - cold.Remaining(100)
		if err := LinkExports(t.Context(), g, budget); err != nil {
			t.Fatal(err)
		}
		if g.Remaining(budget) != 0 || !reflect.DeepEqual(g.Exports, cold.Exports) {
			t.Fatalf("different budget or bindings for %v", sources)
		}
		for _, k := range []ir.ExportKey{order, purchase} {
			if previous != nil && g.Exports[k] != previous[k] {
				t.Fatalf("rebuilt unrelated %v when User changed", k)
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
		if g.Exports != nil || !reflect.DeepEqual(state.Bindings, initial.Exports) || len(state.Rules) != 1 {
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
	for _, shared := range []bool{false, true} {
		b.Run(fmt.Sprintf("shared=%t", shared), func(b *testing.B) {
			benchmarkExportChains(b, shared)
		})
	}
}

func benchmarkExportChains(b *testing.B, shared bool) {
	var rules []ir.ExportRule
	var batches [][]ir.ExportRule
	for i := range 256 {
		key := func(path string) ir.ExportKey { return ir.ExportKey{Path: fmt.Sprintf("%s%d", path, i), Name: "run"} }
		leaf, bridge, api := key("leaf"), key("bridge"), key("api")
		if shared {
			// Independent leaves feed the same two forwarding modules.
			name := fmt.Sprintf("run%d", i)
			bridge = ir.ExportKey{Path: "bridge", Name: name}
			api = ir.ExportKey{Path: "api", Name: name}
		}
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
				plan, err := planExports(b.Context(), previous, prefix)
				if err != nil {
					b.Fatal(err)
				}
				closure, err := solveExports(b.Context(), plan, 2*len(prefix))
				if err != nil {
					b.Fatal(err)
				}
				solved += len(closure.order)
				if reuse {
					previous = prefix
				}
			}
			b.ReportMetric(float64(solved), "proofs/op")
		})
	}
}

// +case=Both directions borrow the same ordered forwarding rules, including
// parallel proofs and self-loops. A source alone cannot shadow a wildcard.
// +link=component://docs/resource.md#跨批次复用导出绑定
func TestExportDependencies(t *testing.T) {
	source := ir.ExportKey{Path: "source", Name: "run"}
	dest := ir.ExportKey{Path: "api", Name: "start"}
	local := ir.ExportKey{Path: "api", Name: "stop"}
	rules := []ir.ExportRule{
		{Key: dest, From: source, Confidence: ir.Constrained},
		{Key: local, Boundary: ir.ExportUnavailable},
		{Key: dest, From: dest, Confidence: ir.Exact},
		{Key: dest, From: source, Confidence: ir.Exact},
	}
	g, err := indexExports(t.Context(), rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(slices.Collect(g.Nodes())) != 3 || g.explicit(source) || !g.explicit(local) {
		t.Fatal("lost isolated export or treated an unbound source as explicit")
	}
	if !slices.Equal(slices.Collect(g.Outgoing(source)), []*ir.ExportRule{&rules[0], &rules[3]}) ||
		!slices.Equal(slices.Collect(g.Incoming(dest)), []*ir.ExportRule{&rules[0], &rules[2], &rules[3]}) {
		t.Fatal("forwarding rules were copied, dropped or reordered")
	}
}

// +case=Replaying a shared source for a new alias must not spend the
// evidence budget again on the existing alias.
// +link=component://docs/resource.md#跨批次复用导出绑定
func TestReplaySharedExportSource(t *testing.T) {
	source := ir.ExportKey{Path: "lib", Name: "run"}
	first := ir.ExportKey{Path: "api", Name: "start"}
	second := ir.ExportKey{Path: "api", Name: "resume"}
	rules := []ir.ExportRule{
		{Key: source, Declaration: ir.DeclarationRef("lib", 0), Space: ir.ValueSpace},
		{Key: first, From: source, Confidence: ir.Exact},
		{Key: second, From: source, Confidence: ir.Exact},
	}
	state := new(ir.ExportSolution)
	base := exportGraph(t, rules[:2], state)
	if err := LinkExports(t.Context(), base, 6); err != nil {
		t.Fatal(err)
	}
	next := exportGraph(t, rules, state)
	// Each rule produces a declaration and a value.
	if err := LinkExports(t.Context(), next, 9); err != nil {
		t.Fatal(err)
	}
	if next.Exports[first] != base.Exports[first] || !reflect.DeepEqual(next.Exports[second], base.Exports[first]) || state.Proofs != 6 {
		t.Fatalf("unexpected bindings or proofs: %+v", state)
	}
}

// +case=An implicit name from export * can be a named forwarding source.
// Adding and removing a local shadow must update the downstream alias.
// +link=component://docs/resource.md#跨批次复用导出绑定
func TestWildcardToNamedExport(t *testing.T) {
	source := ir.ExportKey{Path: "model", Name: "User"}
	member := ir.ExportKey{Path: "barrel", Name: "User"}
	alias := ir.ExportKey{Path: "api", Name: "Account"}
	rules := []ir.ExportRule{
		{Key: source, Declaration: ir.DeclarationRef(source.Path, 0), Space: ir.TypeSpace},
		{Key: ir.ExportKey{Path: member.Path, Wildcard: true}, From: ir.ExportKey{Path: source.Path, Wildcard: true}, Confidence: ir.Exact},
		{Key: alias, From: member, Confidence: ir.Exact},
		{Key: member, Declaration: ir.DeclarationRef(member.Path, 0), Space: ir.TypeSpace},
	}
	state := new(ir.ExportSolution)
	for _, n := range []int{3, 4, 3} {
		g := exportGraph(t, rules[:n], state)
		if err := LinkExports(t.Context(), g, 100); err != nil {
			t.Fatal(err)
		}
		want := rules[0].Declaration
		if n == 4 {
			want = rules[3].Declaration
		}
		if got := g.Exports[alias]; got == nil || len(got.Types) != 1 || got.Types[0].Ref != want {
			t.Fatalf("%d rules: got %+v, want %v", n, got, want)
		}
	}
}
