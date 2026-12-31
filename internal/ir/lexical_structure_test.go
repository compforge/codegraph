package ir

import (
	"errors"
	"testing"
)

func TestRejectInvalidLexicalParents(t *testing.T) {
	for _, decls := range [][]Declaration{
		{{Name: "negative", Parent: -2, Span: Span{End: 10}}},
		{{Name: "self", Parent: 0, Span: Span{End: 10}}},
		{{Name: "missing", Parent: 2, Span: Span{End: 10}}},
		{{Name: "outer", Parent: 1, Span: Span{End: 20}}, {Name: "inner", Parent: 0, Span: Span{Start: 5, End: 10}}},
		{{Name: "sibling", Parent: 1, Span: Span{End: 10}}, {Name: "other", Parent: -1, Span: Span{Start: 20, End: 30}}},
	} {
		for i := range decls {
			decls[i].Kind = "function"
		}
		g := NewSources(AnalysisScope{})
		g.AddDocument(Facts{Path: "a.ts", Declarations: decls})
		if err := g.ForkSources().Index.DeclareSources(t.Context()); err == nil || len(g.Index.Edges) != 0 {
			t.Fatal("accepted invalid lexical parent", decls)
		}
	}
}

// +case=Two reads of a literal key share its source contribution and consume one entity.
// +link=component://docs/compiler/analysis.md#对象字面量
func TestLiteralPropertyIdentity(t *testing.T) {
	const src = "function f(){return {x:1,y:2}}"
	f := Facts{Path: "a.ts", Source: []byte(src), Declarations: []Declaration{{Name: "f", Parent: -1, Span: Span{End: len(src)}}}}
	x := NewGraph(NewAnalysisScope(map[string]Facts{f.Path: f}), Limits{Entities: 3, Relations: 2}).Index
	site := PropertySite{SourceLocation: SourceLocation{Path: f.Path, Span: Span{Start: 21, End: 24}}, Key: Span{Start: 21, End: 22}}
	key := x.LiteralProperty(site, "x")
	if key.IsDeclaration() || key.Path != f.Path || x.LiteralProperty(site, "x") != key || x.Err() != nil {
		t.Fatal(key, x.Err())
	}
	if len(x.Edges) != 2 || x.Edges[0].Span != site.Span || x.Edges[1].Span != site.Span || x.Edges[0].RelationKind != "declares" || x.Edges[0].Source != DocumentRef(f.Path) ||
		x.Edges[1].RelationKind != "encloses" || x.Edges[1].Source != DeclarationRef(f.Path, 0) {
		t.Fatal(x.Edges)
	}
	x.LiteralProperty(PropertySite{SourceLocation: SourceLocation{Path: f.Path, Span: Span{Start: 25, End: 28}}, Key: Span{Start: 25, End: 26}}, "y")
	if !errors.Is(x.Err(), ErrEntityLimit) {
		t.Fatalf("missing property budget error: %v", x.Err())
	}
}
