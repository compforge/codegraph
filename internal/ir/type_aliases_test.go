package ir

import (
	"errors"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// +case=Navigation needs one type declaration. Ambiguous imports preserve
// their candidates on the use without choosing an alias target.
// +link=component://docs/compiler/analysis.md#直接类型别名
func TestDirectAliasEvidence(t *testing.T) {
	f := Facts{Path: "app.ts", References: []Reference{{Owner: 0, Kind: pkg.UsesType, AliasTarget: true, Span: Span{Start: 12, End: 13}}}}
	a, b, c := DeclarationRef(f.Path, 0), DeclarationRef("b.ts", 0), DeclarationRef("c.ts", 0)
	newGraph := func(limits Limits) *Graph {
		g := NewGraph(NewAnalysisScope(map[string]Facts{f.Path: f}), limits)
		g.Index.Nodes[a] = Node{Node: a.Node(), NodeKind: pkg.TypeAlias}
		g.Index.Nodes[b] = Node{Node: b.Node(), NodeKind: pkg.Interface}
		g.Index.Nodes[c] = Node{Node: c.Node(), NodeKind: pkg.Class}
		return g
	}
	bound := ReferenceBinding{Targets: []BindingTarget{{Ref: b, Confidence: Constrained}}}
	g := newGraph(Limits{})
	ambiguous := ReferenceBinding{Targets: []BindingTarget{{Ref: b, Confidence: Constrained}, {Ref: c, Confidence: Constrained}}}
	if err := g.Bind(f, 0, ambiguous, 2); err != nil || len(g.Index.Edges) != 0 || len(g.Bindings) != 1 || len(g.Bindings[0].Targets) != 2 {
		t.Fatalf("ambiguous import: bindings=%v edges=%v err=%v", g.Bindings, g.Index.Edges, err)
	}
	g = newGraph(Limits{Relations: 1, Evidence: 1})
	if err := g.Bind(f, 0, bound, 1); err != nil || len(g.Index.Edges) != 1 || g.Index.Edges[0].Confidence != Constrained || g.Index.EvidenceCount != 1 {
		t.Fatalf("direct alias: edges=%v err=%v", g.Index.Edges, err)
	}
	if got, ok := g.Index.ResolveTypeAlias(a); !ok || got != b {
		t.Fatalf("alias resolved to %v, %v", got, ok)
	}
	g = newGraph(Limits{Relations: 1})
	g.Index.AddEvidence(EdgeKey{Source: DocumentRef(f.Path), Target: a, Kind: pkg.Declares}, Evidence{Confidence: Exact})
	if err := g.Bind(f, 0, bound, 1); !errors.Is(err, ErrEdgeLimit) || len(g.Bindings) != 0 {
		t.Fatalf("exhausted budget: bindings=%v err=%v", g.Bindings, err)
	}
	if _, ok := g.Index.ResolveTypeAlias(a); ok {
		t.Fatal("exhausted budget published a target")
	}
}

// +case=A checked external or builtin alias ends at its origin. No
// synthetic declaration, local navigation or discovery gap is needed.
// +link=component://docs/ir/README.md#直接类型别名完整性
func TestTypeAliasBoundary(t *testing.T) {
	ref := DeclarationRef("api.go", 0)
	for _, origin := range []pkg.TargetOrigin{pkg.OriginBuiltin, pkg.OriginExternal} {
		g := NewGraph(AnalysisScope{}, Limits{})
		g.Index.Nodes[ref] = Node{Node: ref.Node(), NodeKind: pkg.TypeAlias}
		g.CompleteTypeAlias(ref, origin)
		n := g.Index.Nodes[ref]
		if _, ok := g.Index.DirectTypeAlias(ref); ok || n.Level != graph.O2 || n.Alias.Origin != origin || len(g.Index.Edges) != 0 {
			t.Fatalf("%s: binding %+v, level %q", origin, n.Alias, n.Level)
		}
	}
}
