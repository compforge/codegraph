package ir

import (
	"maps"
	"testing"
)

// +case=The same span can be unvisited, bound without a target, or read a value from another document.
// +link=component://docs/resource.md#名称绑定与表达式求解
func TestNameBindingsByDocument(t *testing.T) {
	g := NewGraph(NewAnalysisScope(map[string]Facts{
		"a": {Path: "a"}, "b": {Path: "b"},
	}), Limits{})
	a := SourceLocation{Path: "a", Span: Span{Start: 1, End: 2}}
	b := SourceLocation{Path: "b", Span: a.Span}
	if err := g.BindName(a, NameBinding{}, 0); err != nil {
		t.Fatal(err)
	}
	if _, ok := g.Resolution.Names.Lookup(b); ok {
		t.Fatal("unvisited site already bound")
	}
	for _, site := range []SourceLocation{a, b} {
		if err := g.BindName(site, NameBinding{ValueSite: a}, 0); err != nil {
			t.Fatal(err)
		}
	}
	all := maps.Collect(g.Resolution.Names.All)
	if len(all) != 2 || all[a].ValueSite != (SourceLocation{}) || all[b].ValueSite != a {
		t.Fatal(all)
	}
	g.FinishPreparation()
	if _, ok := g.Resolution.Names.Lookup(a); !ok || g.Resolution.Names.At(b).ValueSite != a {
		t.Fatal("lost call operands")
	}
	g.FinishResolution()
	if len(g.Resolution.Names) != 0 {
		t.Fatal("retained name operands after dispatch")
	}
}

type operandShape int

func (operandShape) Language() string { return "fixture" }

// +case=An evaluated empty result and a missing operand remain distinguishable until preparation finishes.
// +link=component://docs/resource.md#名称绑定与表达式求解
func TestExpressionIdentityByDocument(t *testing.T) {
	g := NewGraph(AnalysisScope{}, Limits{})
	span := Span{Start: 2, End: 3}
	keys := []ExpressionKey{
		{Path: "a", Span: span},
		{Path: "b", Span: span},
		{Path: "a", Span: span, Role: TypeArgument},
		{Path: "a", Span: span, Role: TypeArgument, Slot: 1},
		{Path: "a", Span: span, Shape: operandShape(1)},
		{Path: "a", Span: span, Shape: operandShape(2)},
	}
	for _, key := range keys {
		if _, ok := g.Values.Lookup(key); ok {
			t.Fatalf("aliased key %+v", key)
		}
		g.Values.Record(key, Value{Inputs: []ExpressionKey{key}})
	}
	for _, key := range keys {
		v, ok := g.Values.Lookup(key)
		if !ok || len(v.Inputs) != 1 || v.Inputs[0] != key {
			t.Fatalf("wrong inputs at %+v: %+v", key, v)
		}
	}
	g.Values.Record(keys[0], Value{Types: TypeSet{{Intrinsic: Number}}})
	if got := g.Values.Read(keys[0]); len(got) != 1 || got[0].Intrinsic != Number || g.Values.Len() != len(keys) {
		t.Fatal(got, g.Values.Len())
	}
	g.FinishPreparation()
	if g.Values.Len() != 0 {
		t.Fatal("retained expression values after preparation")
	}
}
