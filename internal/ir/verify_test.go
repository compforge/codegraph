package ir

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

func TestInvalidDeclarationGroups(t *testing.T) {
	for _, groups := range [][][]int{{{}}, {{0}}, {{-1, 0}}, {{0, 3}}, {{1, 1}}, {{0, 1}, {2, 1}}} {
		f := Facts{Path: "types.ts", Declarations: make([]Declaration, 3), DeclarationGroups: groups}
		x := NewSources(NewAnalysisScope(map[string]Facts{f.Path: f})).Index
		if err := x.DeclareSources(t.Context()); err == nil || !strings.Contains(err.Error(), "types.ts: declaration group") {
			t.Errorf("groups %v: %v", groups, err)
		}
	}
}

func mergedGraph(t *testing.T) *Graph {
	t.Helper()
	d := Declaration{Kind: "interface", Name: "Item", Parent: -1}
	f := Facts{
		Path: "types.ts", Declarations: []Declaration{d, d, d}, DeclarationGroups: [][]int{{0, 1}},
		References: []Reference{{Kind: pkg.UsesType, Owner: -1}},
	}
	g := NewGraph(NewAnalysisScope(map[string]Facts{f.Path: f}), Limits{})
	if err := g.Index.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.Uses[f.Path] = []Use{{
		UseSite:    UseSite{Form: pkg.UsesType, Owner: -1},
		Resolution: pkg.Resolution{Origin: pkg.OriginRepository, Status: pkg.StatusResolved},
		Bindings:   []UseBinding{{Target: DeclarationRef(f.Path, 0), Evidence: Evidence{Confidence: Exact}}, {Target: DeclarationRef(f.Path, 1), Evidence: Evidence{Confidence: Constrained}}},
	}}
	return g
}

// +case=Distinct declaration proofs keep their strength even when they share a symbol.
func TestBindingIdentity(t *testing.T) {
	g := mergedGraph(t)
	x := g.Index
	a, b, c := DeclarationRef("types.ts", 0), DeclarationRef("types.ts", 1), DeclarationRef("types.ts", 2)
	mixed := x.UniqueBindingTargets([]BindingTarget{{a, Speculative}, {b, Constrained}, {a, Exact}})
	if !slices.Equal(mixed, []BindingTarget{{a, Exact}, {b, Constrained}}) || x.TargetState(mixed) != Candidates {
		t.Fatalf("mixed strengths: %+v", mixed)
	}
	exact := x.UniqueBindingTargets([]BindingTarget{{a, Exact}, {b, Exact}})
	if len(exact) != 2 || x.TargetState(exact) != Bound {
		t.Fatalf("one symbol: %+v", exact)
	}
	for _, refs := range [][]Ref{
		{a, b, c},
		{ExportItemRef("types.ts", 0), ExportItemRef("types.ts", 1)},
		{ImportItemRef("app.ts", 0, 0), ImportItemRef("app.ts", 0, 1)},
	} {
		var targets []BindingTarget
		var u Use
		for _, r := range refs {
			targets = append(targets, BindingTarget{r, Exact})
			u.Bindings = append(u.Bindings, UseBinding{Target: r})
		}
		u.Resolve(x, pkg.OriginUnknown, pkg.StatusUnresolved)
		targets = x.UniqueBindingTargets(targets)
		if u.Status != pkg.StatusAmbiguous || len(targets) != len(refs) || x.TargetState(targets) != Candidates {
			t.Fatalf("distinct targets: %+v, %+v", targets, u)
		}
		for _, target := range targets {
			if target.Confidence != Constrained {
				t.Fatal(targets)
			}
		}
	}
	edge := EdgeProof{
		Key:      EdgeKey{Source: DocumentRef("types.ts"), Target: Ref{}, Kind: pkg.UsesType, Path: "types.ts"},
		Evidence: Evidence{Confidence: Exact},
	}
	for _, r := range []Ref{a, b} {
		edge.Key.Target = r
		x.AddEvidence(edge.Key, edge.Evidence)
	}
	if findings := x.Conflicts(); len(findings) != 0 {
		t.Fatal(findings)
	}
	edge.Key.Target = c
	x.AddEvidence(edge.Key, edge.Evidence)
	if findings := x.Conflicts(); len(findings) != 1 || findings[0].Code != "conflicting_binding" {
		t.Fatal(findings)
	}
}

// +case=Reject inconsistent identities even when every relation endpoint exists.
// +link=component://docs/ir/README.md#声明与符号身份
func TestVerify(t *testing.T) {
	g := mergedGraph(t)
	if err := g.Verify(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := g.Verify(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for name, damage := range map[string]func(*Graph, *Use){
		"anchor":          func(g *Graph, u *Use) { g.Index.groups[u.Bindings[0].Target].ID.Anchor = u.Bindings[1].Target },
		"backlink":        func(g *Graph, u *Use) { delete(g.Index.groups, u.Bindings[1].Target) },
		"ordinal":         func(_ *Graph, u *Use) { u.Ordinal = 1 },
		"table":           func(_ *Graph, u *Use) { u.Form = pkg.Calls },
		"dangling":        func(_ *Graph, u *Use) { u.Bindings[0].Target = DeclarationRef("types.ts", 3) },
		"false ambiguity": func(_ *Graph, u *Use) { u.Status = pkg.StatusAmbiguous },
		"lost ambiguity":  func(_ *Graph, u *Use) { u.Bindings[1].Target = DeclarationRef("types.ts", 2) },
		"builtin":         func(_ *Graph, u *Use) { u.Origin = pkg.OriginBuiltin },
		"empty":           func(_ *Graph, u *Use) { u.Bindings = nil },
		"relation":        func(g *Graph, _ *Use) { g.Index.Edges[0].Target = DocumentRef("missing") },
	} {
		t.Run(name, func(t *testing.T) {
			g := mergedGraph(t)
			damage(g, &g.Uses["types.ts"][0])
			if err := g.Verify(t.Context()); err == nil || !strings.Contains(err.Error(), "types.ts") {
				t.Fatalf("verify: %v", err)
			}
		})
	}
}

// +case=A declaration can coexist with a blocked dispatch at the same site.
// +link=component://docs/compiler/pipeline.md#阶段验证与调试
func TestVerifyMemberEvidence(t *testing.T) {
	g := mergedGraph(t)
	at := SourceLocation{Path: "types.ts"}
	declaration := Selection{Known: true, Members: []MethodTarget{{BindingTarget: BindingTarget{Ref: DeclarationRef(at.Path, 0), Confidence: Exact}}}}
	blocked := Selection{Known: true}
	g.Preparation.PropertyReferences = map[SourceLocation]Selection{at: declaration}
	g.Selections[at] = blocked
	if err := g.VerifyBindings(t.Context()); err != nil {
		t.Fatal(err)
	}
	projected := declaration
	projected.ProjectedOperand = true
	for name, invalid := range map[string]Selection{
		"unknown":    {},
		"empty":      blocked,
		"dispatch":   projected,
		"incomplete": {Known: true, Parts: []Selection{declaration, blocked}},
	} {
		g.Preparation.PropertyReferences[at] = invalid
		if err := g.VerifyBindings(t.Context()); err == nil || !strings.Contains(err.Error(), "declaration-only") {
			t.Errorf("%s: %v", name, err)
		}
	}
	g.Preparation.PropertyReferences[at] = declaration
	g.Selections[at] = projected
	if err := g.VerifyBindings(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.Selections[at] = Selection{Known: true, ProjectedOperand: true}
	if err := g.VerifyBindings(t.Context()); err == nil || !strings.Contains(err.Error(), "projected selection") {
		t.Errorf("empty projection: %v", err)
	}
}
