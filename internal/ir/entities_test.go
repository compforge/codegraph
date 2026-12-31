package ir

import "testing"

// +case=The first binding distinguishes anonymous function locals from the
// namespace body. Parent declarations supply ownership independently.
// +link=component://docs/admission.md#局部绑定与依赖归属
func TestDeclarationLocality(t *testing.T) {
	layout := NewScopeFacts(100)
	ns := layout.AddScope(Span{End: 100}, 0, "namespace")
	body := layout.AddScope(Span{End: 99}, ns, "block")
	block := layout.AddScope(Span{End: 98}, body, "block")
	anon := layout.AddScope(Span{End: 97}, block, "function")
	f := Facts{Path: "app.ts", Lexical: layout.BeginAnalysis()}
	const unbound = -1
	cases := []struct {
		name, kind      string
		parent, scope   int
		callable, local bool
		owner           int
	}{
		{"run", "function", -1, 0, false, false, -1},
		{"anon", "variable", -1, anon, false, true, -1},
		{"moduleValue", "constant", 0, 0, false, false, -1},
		{"nsValue", "variable", -1, ns, false, false, -1},
		{"body", "constant", -1, body, false, false, -1},
		{"nested", "variable", -1, block, false, true, -1},
		{"namespace", "namespace", -1, unbound, false, false, -1},
		{"module", "module", 6, unbound, false, false, -1},
		{"global", "variable", 7, unbound, false, false, -1},
		{"fn", "variable", 0, unbound, true, false, -1},
		{"local", "constant", 9, unbound, false, true, 9},
		{"class", "class", 0, unbound, false, false, -1},
		{"member", "variable", 11, unbound, false, true, -1},
		{"handler", "property", 11, unbound, true, false, -1},
		{"temp", "variable", 13, unbound, false, true, 13},
		{"direct", "variable", 0, unbound, false, true, 0},
	}
	for i, tc := range cases {
		f.Declarations = append(f.Declarations, Declaration{Name: tc.name, Kind: tc.kind, Parent: tc.parent, Span: Span{Start: i, End: 100 - i}, Callable: tc.callable})
		if tc.scope >= 0 {
			f.Lexical.Add(Binding{Name: tc.name, Scope: tc.scope, Target: i})
		}
	}
	f.Lexical.Add(Binding{Name: "alias", Scope: 0, Target: 1})
	f.Lexical.Add(Binding{Name: "shadow", Scope: anon, Target: -1})
	x := NewSources(NewAnalysisScope(map[string]Facts{f.Path: f})).Index
	if err := x.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	index, err := (&Result{Index: x}).EmitIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range cases {
		ref := DeclarationRef(f.Path, i)
		entity := x.Nodes[ref]
		owner, ok := index.InitializerOwner(ref)
		if entity.Local != tc.local || entity.Callable != (tc.callable || i == 0) || ok != (tc.owner >= 0) || ok && owner != DeclarationRef(f.Path, tc.owner) {
			t.Errorf("%s local=%v callable=%v owner=%v found=%v", tc.name, entity.Local, entity.Callable, owner, ok)
		}
	}
}
