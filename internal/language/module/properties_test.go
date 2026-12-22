package module

import (
	"errors"
	"maps"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Each written clause needs its own target. Rebinding the same facts
// must discard incomplete answers, including those from a failed budget.
// +link=component://docs/analysis.md#联合类型筛选
func TestInheritedProperties(t *testing.T) {
	child, left, right := ir.Span{Start: 1}, ir.Span{Start: 2}, ir.Span{Start: 3}
	first, second := ir.Span{Start: 10}, ir.Span{Start: 20}
	f := ir.Facts{Path: "types.ts", Declarations: []ir.Declaration{
		{NameSpan: child}, {NameSpan: left}, {NameSpan: right},
	}, Values: &ir.ValueFlow{
		Properties:    map[ir.Span]map[string]bool{child: {"label": true}, left: {"size": true}, right: {"note": false}},
		PropertyBases: map[ir.Span][]ir.Span{child: {first, second}},
	}}
	scope := ir.NewBuildScope(map[string]ir.Facts{f.Path: f}, "")
	ref := ir.DeclarationRef(f.Path, 0)
	receiver := ir.Type{Symbol: ir.SymbolID{Anchor: ref}}
	resolver := func(limit int, span ir.Span) *valueResolver {
		g := ir.NewGraph(scope, ir.Limits{TypeSteps: limit})
		// Bind in reverse order so matching by position would fail.
		g.Index.Add(ir.Edge{Source: ref, Target: ir.DeclarationRef(f.Path, 2), Kind: pkg.Extends, Span: span})
		g.Index.Add(ir.Edge{Source: ref, Target: ir.DeclarationRef(f.Path, 1), Kind: pkg.Extends, Span: first})
		if err := g.IndexHierarchy(t.Context()); err != nil {
			t.Fatal(err)
		}
		return Rules{}.values(t.Context(), g, 10)
	}
	if got, err := resolver(0, first).properties(receiver); err != nil || got != nil {
		t.Fatalf("ambiguous clause and missing clause: %v %v", got, err)
	}
	limited := resolver(4, second)
	var limit *ir.LimitError
	if got, err := limited.properties(receiver); got != nil || !errors.As(err, &limit) || limit.Resource != "TypeSteps" || len(limited.inheritedProperties) != 0 {
		t.Fatalf("budget: %v %v", got, err)
	}
	v := resolver(0, second)
	want := map[string]bool{"label": true, "size": true, "note": false}
	got, err := v.properties(receiver)
	if err != nil || !maps.Equal(got, want) || len(f.Values.Properties[child]) != 1 {
		t.Fatalf("complete shape: %v %v", got, err)
	}
	steps := v.graph.Values.Steps
	if again, err := v.properties(receiver); err != nil || !maps.Equal(again, want) || v.graph.Values.Steps != steps {
		t.Fatalf("cached shape: %v %v", again, err)
	}
}

// +case=An indexed model can return a different, non-recursive type.
// Its key domain and runtime refinement are independent.
// +link=component://docs/analysis.md#索引签名
func TestLibraryIndex(t *testing.T) {
	const table ir.IntrinsicType = "example.StringTable"
	text := ir.Type{Intrinsic: ir.String, Confidence: ir.Constrained}
	v := valueResolver{graph: &ir.Graph{Values: ir.NewValueGraph(100)}, library: ir.Library{Types: map[ir.IntrinsicType]ir.LibraryType{
		table: {Index: &ir.LibraryIndex{Keys: []ir.IntrinsicType{ir.Number}, Value: text}},
	}}}
	input := ir.Type{Intrinsic: table, Confidence: ir.Constrained}
	wrapped := input
	wrapped.Layers = []ir.TypeLayer{ir.ArrayLayer}
	if v.library.Index(wrapped) != nil {
		t.Fatal("element index escaped its container")
	}
	if v.library.IsDynamic(input) {
		t.Fatal("an index cannot establish a dynamic value")
	}
	for _, key := range []ir.IntrinsicType{ir.Number, ""} {
		got := v.indexSelection(input, key, "")
		if !got.IndexRead || !got.OpenIndex || got.BuiltinProperty == nil || !got.BuiltinProperty.SameType(text) || len(got.Members) != 0 {
			t.Errorf("key %q: %+v", key, got)
		}
	}
	for _, receiver := range []ir.Type{input, text} {
		got := v.indexSelection(receiver, ir.String, "label")
		if got.HasResult() {
			t.Errorf("unexpected field: %+v", got)
		}
	}
}
