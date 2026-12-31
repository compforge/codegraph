package binding

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func directCallGraph(names ...string) *ir.Graph {
	f := ir.Facts{Path: "app"}
	var sites []ir.CallSite
	for i, name := range names {
		f.Calls = append(f.Calls, ir.Call{Name: name, Span: ir.Span{Start: i * 10, End: i*10 + 9}})
		if name != "conversion" {
			sites = append(sites, ir.CallSite{Ordinal: i, Owner: 7, Excluded: name == "external"})
		}
	}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{})
	g.Calls[f.Path] = sites
	return g
}

// +case=An authoritative selection excludes name hints and generic value
// lookup, including for empty selections. A stored implementation leaves
// the lexical callee and original ordinal intact.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func TestDirectCallSelection(t *testing.T) {
	g := directCallGraph("conversion", "method", "external", "empty", "field", "disabled")
	method := ir.MethodTarget{BindingTarget: ir.BindingTarget{Ref: ir.DeclarationRef("base", 1), Confidence: ir.Exact}, Inherited: true}
	value := ir.BindingTarget{Ref: ir.DeclarationRef("work", 0), Confidence: ir.Constrained}
	field := &ir.ReferenceBinding{Basis: "typed_member", Targets: []ir.BindingTarget{{Ref: ir.DeclarationRef("box", 0)}}}
	sites := g.Calls["app"]
	sites[3].Callee = field
	var reads []string
	rules := CallRules{
		Lookup: func(q ir.CallOperand) (ir.DirectCall, error) {
			reads = append(reads, q.Name)
			call := ir.DirectCall{Lookup: ir.SelectedMember}
			switch q.Name {
			case "method":
				call.Methods = []ir.MethodTarget{method}
			case "field":
				if q.Callee != field || q.Owner != 7 || q.Location().Start != 40 {
					t.Fatal(q)
				}
				call.Stored = ir.CallableBinding{Targets: []ir.BindingTarget{value}, Basis: "callable_binding"}
			case "disabled":
				call.Lookup = ir.CallDisallowed
			}
			return call, nil
		},
		Hints: func(ir.CallOperand, *CallHints) error { t.Fatal("unexpected hint"); return nil },
		Callable: func(ir.CallOperand) (ir.CallableBinding, error) {
			t.Fatal("unexpected callable lookup")
			return ir.CallableBinding{}, nil
		},
		Unbound: func(q ir.CallOperand) ir.UnboundCallee {
			if q.Name != "empty" {
				t.Fatal(q.Name)
			}
			return ir.DynamicCallee
		},
	}
	if err := ResolveCalls(t.Context(), g, g.Scope.Names, 2, rules); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reads, []string{"method", "empty", "field", "disabled"}) || g.ProofCount() != 2 || g.FlowSteps != 0 {
		t.Fatal(reads, g.ProofCount(), g.FlowSteps)
	}
	want := ir.UseBinding{Target: method.Ref, Roles: ir.RoleCall, Evidence: ir.Evidence{Basis: "inherited_method", Confidence: ir.Constrained}}
	if len(sites[0].Targets) != 1 || sites[0].Targets[0] != want || sites[0].Ordinal != 1 {
		t.Fatal(sites[0])
	}
	if sites[1].TargetGap() != "" || sites[2].TargetGap() != ir.MissingTarget || sites[4].TargetGap() != "" || sites[4].Unbound != ir.DisallowedCallee {
		t.Fatal(sites)
	}
	target, ok := ir.SingleCallee(sites[3].Targets)
	if !ok || target != value.Ref || sites[3].Callee != field || field.Targets[0].Ref.Path != "box" {
		t.Fatal(sites[3])
	}
}

// +case=Proofs are distinct by basis and bounded confidence. Hint order
// survives duplicates, while assignments can also contribute a function.
// +link=component://docs/compiler/pipeline.md#调用解析的证据
func TestDirectCallHints(t *testing.T) {
	method := ir.MethodTarget{BindingTarget: ir.BindingTarget{Ref: ir.DeclarationRef("api", 0), Confidence: ir.Exact}}
	for _, tc := range []struct {
		lookup ir.CallLookup
		limit  int
		want   error
	}{
		{ir.CallableFallback, 2, ir.ErrEdgeLimit},
		{ir.CallableFallback, 3, nil},
		{ir.CallableAlternatives, 3, ir.ErrEvidenceLimit},
		{ir.CallableAlternatives, 4, nil},
	} {
		g := directCallGraph("f")
		rules := CallRules{
			Lookup: func(ir.CallOperand) (ir.DirectCall, error) { return ir.DirectCall{Lookup: tc.lookup}, nil },
			Hints: func(_ ir.CallOperand, h *CallHints) error {
				for _, c := range []ir.Confidence{ir.Speculative, ir.Speculative, ir.Constrained, ir.Constrained} {
					if err := h.Add(method, "receiver_type", c); err != nil {
						return err
					}
				}
				if h.Remaining() != tc.limit-2 {
					t.Fatal(h.Remaining())
				}
				return h.Add(method, "lexical_receiver", ir.Constrained)
			},
			Callable: func(ir.CallOperand) (ir.CallableBinding, error) {
				if tc.lookup == ir.CallableFallback {
					t.Fatal("fallback after a match")
				}
				return ir.CallableBinding{Basis: "callable_binding", Targets: []ir.BindingTarget{method.BindingTarget}}, nil
			},
		}
		err := ResolveCalls(t.Context(), g, g.Scope.Names, tc.limit, rules)
		proofs := g.Calls["app"][0].Targets
		if !errors.Is(err, tc.want) {
			t.Fatal(tc, err)
		}
		if err != nil {
			if len(proofs) != 0 || g.ProofCount() != 0 {
				t.Fatal("partial bindings", proofs)
			}
			continue
		}
		want := []string{"receiver_type", "receiver_type", "lexical_receiver", "callable_binding"}
		conf := []ir.Confidence{ir.Speculative, ir.Constrained, ir.Constrained, ir.Exact}
		if len(proofs) != tc.limit || g.ProofCount() != tc.limit {
			t.Fatal(tc, proofs)
		}
		for i, p := range proofs {
			if p.Target != method.Ref || p.Basis != want[i] || p.Confidence != conf[i] {
				t.Fatal(i, p)
			}
		}
		for _, group := range [][]ir.UseBinding{proofs, proofs[:1], {{Target: ir.DocumentRef("lib"), Evidence: ir.Evidence{Confidence: ir.Exact}}}} {
			if _, ok := ir.SingleCallee(group); ok {
				t.Fatal("unsafe propagation", group)
			}
		}
	}
}

// +case=Repeating direct lookup must neither consume another proof nor
// restart a pending callback or an operation ruled out by the checker.
// +link=component://docs/compiler/pipeline.md#调用点完整性
func TestDirectCallTargetGaps(t *testing.T) {
	g := directCallGraph("bound", "callback", "disabled", "unchecked")
	sites := g.Calls["app"]
	if err := g.BindCall(&sites[0], 1, ir.UseBinding{Target: ir.DeclarationRef("lib", 0)}); err != nil {
		t.Fatal(err)
	}
	g.RecordUnbound(&sites[1], ir.DynamicCallee)
	g.RecordUnbound(&sites[2], ir.DisallowedCallee)
	lookups := 0
	rules := CallRules{Lookup: func(q ir.CallOperand) (ir.DirectCall, error) {
		lookups++
		if q.Name != "unchecked" {
			t.Fatalf("repeated lookup for %s", q.Name)
		}
		return ir.DirectCall{Lookup: ir.CallDisallowed}, nil
	}}
	for range 2 {
		if err := ResolveCalls(t.Context(), g, g.Scope.Names, 1, rules); err != nil {
			t.Fatal(err)
		}
	}
	if lookups != 1 || g.ProofCount() != 1 {
		t.Fatal(lookups, g.ProofCount())
	}
}

func TestUnboundDirectCalls(t *testing.T) {
	g := directCallGraph("builtin", "possible", "dynamic", "unknown")
	kinds := map[string]ir.UnboundCallee{"builtin": ir.BuiltinCallee, "possible": ir.PossibleBuiltin, "dynamic": ir.DynamicCallee, "unknown": ir.UnknownCallee}
	rules := CallRules{
		Lookup:  func(ir.CallOperand) (ir.DirectCall, error) { return ir.DirectCall{Lookup: ir.HintsOnly}, nil },
		Hints:   func(ir.CallOperand, *CallHints) error { return nil },
		Unbound: func(q ir.CallOperand) ir.UnboundCallee { return kinds[q.Name] },
	}
	if err := ResolveCalls(t.Context(), g, g.Scope.Names, 0, rules); err != nil {
		t.Fatal(err)
	}
	sites := g.Calls["app"]
	if sites[0].Origin != pkg.OriginBuiltin || sites[0].TargetGap() != "" || sites[1].TargetGap() != ir.MissingEvidence || sites[1].Origin == pkg.OriginBuiltin || sites[2].Unbound != ir.DynamicCallee || sites[3].Unbound != ir.UnknownCallee {
		t.Fatal(sites)
	}
}

// +case=Write validation can discard a selected method without spending
// proof budget. Cancellation stops the next application.
func TestDirectCallDeferral(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g := directCallGraph("pending", "later")
	rules := CallRules{
		Lookup: func(q ir.CallOperand) (ir.DirectCall, error) {
			if q.Name != "pending" {
				t.Fatal(q.Name)
			}
			method := ir.MethodTarget{BindingTarget: ir.BindingTarget{Ref: ir.DeclarationRef("lib", 0), Confidence: ir.Exact}}
			return ir.DirectCall{Lookup: ir.SelectedMember, Methods: []ir.MethodTarget{method}}, nil
		},
		Defer: func(q ir.CallOperand, lookup ir.CallLookup, site *ir.CallSite, proofs []ir.UseBinding) (bool, error) {
			if _, ok := ir.SingleCallee(proofs); !ok || lookup != ir.SelectedMember || len(site.Targets) != 0 {
				t.Fatal(q, proofs)
			}
			cancel()
			return true, nil
		},
	}
	err := ResolveCalls(ctx, g, g.Scope.Names, 0, rules)
	if !errors.Is(err, context.Canceled) || g.ProofCount() != 0 || len(g.Calls["app"][0].Targets) != 0 {
		t.Fatal(err, g.Calls)
	}
}
