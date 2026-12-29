package ir

import "testing"

// +case=Collecting multiple matches must not overwrite an intervening
// declaration in another binding space.
func TestDeclaredBindingSpaces(t *testing.T) {
	facts := NewScopeFacts(20)
	table := facts.BeginAnalysis()
	for i, space := range []BindingSpace{ValueSpace, TypeSpace, ValueSpace} {
		table.Add(Binding{Name: "item", Span: Span{Start: i, End: i + 1}, Space: space, Target: i})
	}
	values := table.Declared(0, "item", ValueSpace)
	if len(values) != 2 || values[0].Target != 0 || values[1].Target != 2 {
		t.Fatalf("values = %+v", values)
	}
	types := table.Declared(0, "item", TypeSpace)
	if len(types) != 1 || cap(types) != 1 || types[0].Target != 1 {
		t.Fatalf("type = %+v, capacity = %d", types, cap(types))
	}
	if got := table.Declared(0, "item", NamespaceSpace); len(got) != 0 {
		t.Fatalf("unexpected namespace bindings: %+v", got)
	}
}

// +case:id=unsupported_shadow,desc=`A binding without a publishable declaration still shadows the enclosing name`
func TestSymbolTablePreservesUnsupportedShadow(t *testing.T) {
	facts := NewScopeFacts(100)
	inner := facts.AddScope(Span{Start: 20, End: 80}, 0, "function")
	class := facts.AddScope(Span{Start: 50, End: 80}, 0, "class")
	facts.AddScope(Span{Start: 50, End: 60}, 0, "method")
	table := facts.BeginAnalysis()
	table.Add(Binding{Name: "value", Scope: 0, Target: 0, Span: Span{Start: 0, End: 10}})
	table.Add(Binding{Name: "value", Scope: inner, Target: -1, Span: Span{Start: 25, End: 30}})
	got := table.Lookup("value", Span{Start: 40, End: 45})
	if len(got) != 1 || got[0].Target != -1 {
		t.Fatalf("incorrect fallback: %+v", got)
	}
	outer := table.Lookup("value", Span{Start: 90, End: 95})
	if len(outer) != 1 || outer[0].Target != 0 {
		t.Fatal(outer)
	}
	table.Add(Binding{Name: "methodOnly", Scope: class, Target: 1, Span: Span{Start: 51, End: 52}})
	if got := table.Lookup("methodOnly", Span{Start: 55, End: 56}); len(got) != 0 {
		t.Fatal("method lookup ignored language-selected parent", got)
	}
}
