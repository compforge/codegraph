package inspect_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/backend/inspect"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=The read of a function value and both enclosing calls remain
// independently addressable even without navigation occurrences.
// +link=component://docs/backend/README.md#按源码位置查询
func TestAtNestedUses(t *testing.T) {
	const path, src = "lib.ts", "π(fn()) "
	start := strings.Index(src, "fn")
	outer := ir.Span{End: len(src) - 1}
	inner := ir.Span{Start: start, End: outer.End - 1}
	name := ir.Span{Start: start, End: start + 2}
	f := ir.Facts{Path: path, Source: []byte(src),
		Calls:      []ir.Call{{Name: "π", Span: outer}, {Name: "fn", Span: inner}},
		References: []ir.Reference{{Name: "fn", Span: name}},
	}
	v, err := (&ir.Result{Index: ir.NewIndex(map[string]ir.Facts{path: f}), Uses: map[string][]ir.Use{path: {
		{UseSite: ir.UseSite{Form: pkg.Calls, Owner: -1}},
		{UseSite: ir.UseSite{Form: pkg.Calls, Ordinal: 1, Owner: -1}},
		{UseSite: ir.UseSite{Form: ir.CallTargetUse, Owner: -1}},
	}}}).View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		offset int
		want   []ir.Span
	}{
		{-1, nil}, {0, []ir.Span{outer}}, {start, []ir.Span{name, inner, outer}},
		{name.End, []ir.Span{inner, outer}}, {inner.End, []ir.Span{outer}},
		{outer.End, nil}, {len(src), nil},
	} {
		var got []ir.Span
		for _, m := range inspect.At(v, path, tc.offset) {
			if m.Owner != ir.DocumentRef(path) {
				t.Fatalf("wrong owner %v", m.Owner)
			}
			got = append(got, m.Span)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("byte %d: got %v, want %v", tc.offset, got, tc.want)
		}
	}
	if got := inspect.At(v, "missing.ts", start); len(got) != 0 {
		t.Fatal(got)
	}
}

// +case=Even identical source ranges and forms can have independent
// failures. Changing one answer must not alter the next consumer's proof.
func TestAtCoincidentUses(t *testing.T) {
	const path = "a.ts"
	span := ir.Span{End: 6}
	f := ir.Facts{Path: path, Source: []byte("load()"), ResourceReferences: []ir.ResourceReference{
		{Name: "first", Span: span}, {Name: "second", Span: span}, {Name: "third", Span: span},
	}}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{path: f}), ir.Limits{})
	for i, code := range []string{"resource_not_loaded", "unresolved_resource", ""} {
		u := ir.Use{UseSite: ir.UseSite{Form: pkg.UsesResource, Ordinal: i, Owner: -1}}
		if code != "" {
			g.RecordUseFinding(&u, ir.Finding{Path: path, Span: span, Relation: string(u.Form), Code: code})
		} else {
			u.Bindings = []ir.UseBinding{{Target: ir.DocumentRef("data"), Roles: ir.RoleResource, Evidence: ir.Evidence{Location: &ir.SourceLocation{Path: path, Span: span}}}}
		}
		g.Uses[path] = append(g.Uses[path], u)
	}
	v, err := g.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got := inspect.At(v, path, 2)
		if len(got) != 3 || got[0].Finding == nil || got[0].Finding.Code != "resource_not_loaded" || got[1].Finding == nil || got[1].Finding.Code != "unresolved_resource" || got[2].Finding != nil {
			t.Fatalf("wrong findings or order: %+v", got)
		}
		got[0].Finding.Code = "changed"
		if got[2].Bindings[0].Location.Path != path {
			t.Fatal("shared evidence location")
		}
		got[2].Bindings[0].Location.Path = "changed"
	}
}
