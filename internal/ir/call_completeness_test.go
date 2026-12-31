package ir

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// +case=Call diagnostics describe the final use, while target gaps select
// work still possible in the current phase.
// +link=component://docs/compiler/pipeline.md#调用点完整性
func TestCallCompleteness(t *testing.T) {
	for _, tc := range []struct {
		name          string
		kind          UnboundCallee
		origin        pkg.TargetOrigin
		before, after graph.GapKind
		status        pkg.ResolutionStatus
		code          string
	}{
		{"static", UnknownCallee, "", MissingTarget, MissingTarget, pkg.StatusUnresolved, "unresolved_call"},
		{"callback", DynamicCallee, "", MissingTarget, "", pkg.StatusDynamic, "dynamic_call"},
		{"disallowed", DisallowedCallee, "", "", "", pkg.StatusDynamic, "dynamic_call"},
		{"builtin", BuiltinCallee, "", "", "", pkg.StatusResolved, ""},
		{"possible builtin", PossibleBuiltin, "", MissingEvidence, MissingEvidence, pkg.StatusUnresolved, ""},
		{"outside fallback", DynamicCallee, pkg.OriginExternal, MissingTarget, "", pkg.StatusResolved, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := NewGraph(AnalysisScope{}, Limits{})
			s := &CallSite{Origin: tc.origin}
			g.EvaluateCall(s)
			check := func(want graph.GapKind) {
				t.Helper()
				gaps := slices.Collect(s.Gaps(g.Plan.gapContext()))
				if want == "" {
					if len(gaps) != 0 || s.Level != graph.O2 {
						t.Fatalf("unexpected gaps %v, level %q", gaps, s.Level)
					}
				} else if len(gaps) != 1 || gaps[0] != (graph.Gap{Kind: want, Required: graph.O1}) || s.Level != graph.O0 {
					t.Fatalf("want %q, got gaps %v, level %q", want, gaps, s.Level)
				}
			}
			check(UncheckedTarget)
			g.RecordUnbound(s, tc.kind)
			check(tc.before)
			u, code := g.AddCallUse("app.ts", s)
			check(tc.after)
			if code != tc.code || u.Status != tc.status {
				t.Fatalf("resolution %+v, diagnostic %q", u.Resolution, code)
			}
		})
	}
}

// +case=An observed argument wins over a fallback origin. A failed proof
// reservation keeps the previous level and the entire target gap.
func TestCallTargetProgress(t *testing.T) {
	g := NewGraph(AnalysisScope{}, Limits{})
	g.Plan.DemandDriven = true
	s := &CallSite{Origin: pkg.OriginExternal}
	g.RecordUnbound(s, DynamicCallee)
	proof := UseBinding{Target: DeclarationRef("app.ts", 0), Evidence: Evidence{Confidence: Constrained}}
	if err := g.BindCall(s, 0, proof); err != ErrEvidenceLimit || s.TargetGap() != MissingTarget || s.Level != graph.O0 {
		t.Fatal(err, s)
	}
	if err := g.BindCall(s, 1, proof); err != nil || s.TargetGap() != "" || s.Level != graph.O1 {
		t.Fatal(err, s)
	}
	u, code := g.AddCallUse("app.ts", s)
	if u.Origin != pkg.OriginRepository || u.Status != pkg.StatusResolved || code != "" || len(u.Bindings) != 1 || u.Bindings[0].Target != proof.Target {
		t.Fatal(u, code)
	}
}

// +case=The current callee binding identifies its invocation even when
// another binding has the same ordinal and the use slice has moved.
// +link=component://docs/compiler/pipeline.md#调用点完整性
func TestInvocationBinding(t *testing.T) {
	const path = "main.ts"
	f := Facts{Path: path, References: []Reference{{Kind: CallTargetUse}}}
	g := NewGraph(NewAnalysisScope(map[string]Facts{path: f}), Limits{})
	g.Bindings = []ReferenceBinding{{Path: path}, {Path: path}}
	g.linkReferenceBinding(1)
	ref := &g.Discovery[path].References[0]

	g.Uses[path] = make([]Use, 0, 2)
	g.AddUse(path, Use{UseSite: UseSite{Form: pkg.Extends}})
	call, _ := g.AddCallUse(path, &CallSite{Callee: g.BindingFor(*ref), Ordinal: 3})
	g.RecordUseFinding(call, Finding{Code: "unresolved_call"})
	g.AddCallUse(path, &CallSite{Callee: &g.Bindings[0], Ordinal: 4})
	g.AddCallUse(path, &CallSite{Ordinal: 5})

	got := g.Invocation(*ref)
	if got != &g.Uses[path][1] || got.Ordinal != 3 || got.FindingID != 1 {
		t.Fatalf("wrong invocation: %+v", got)
	}
}
