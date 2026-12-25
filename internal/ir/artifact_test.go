package ir

import (
	"bytes"
	"encoding/gob"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=Two uses at one byte range retain distinct diagnostics. A synthetic
// identity can carry a path even when it has no declaration ordinal.
// +link=component://docs/ir.md#跨进程复用
func TestArtifactIdentity(t *testing.T) {
	const path = "types.ts"
	g := mergedGraph(t)
	prop := g.Index.LiteralProperty(PropertySite{SourceLocation: SourceLocation{Path: path}}, "id")
	g.Bindings = []ReferenceBinding{{Path: path, Targets: []BindingTarget{{DeclarationRef(path, 0), Constrained}, {prop, Speculative}}}}
	g.Uses[path][0].Direct = &prop
	f := g.Index.Files[path]
	for _, code := range []string{"missing", "unsupported"} {
		u := Use{UseSite: UseSite{Form: pkg.Calls, Ordinal: len(f.Calls), Owner: -1}}
		u.Resolve(g.Index, pkg.OriginUnknown, pkg.StatusUnresolved)
		f.Calls = append(f.Calls, Call{Name: code})
		g.RecordUseGap(&u, Gap{Path: path, Code: code})
		g.Uses[path] = append(g.Uses[path], u)
	}
	g.Index.Files[path] = f
	want := g.View()
	var buf bytes.Buffer
	if err := want.Encode(t.Context(), gob.NewEncoder(&buf)); err != nil {
		t.Fatal(err)
	}
	got, err := DecodeView(t.Context(), gob.NewDecoder(&buf))
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasEntity(prop) || !reflect.DeepEqual(slices.Collect(got.Bindings()), g.Bindings) {
		t.Fatalf("bindings after decode: %+v", got.bindings)
	}
	for i := range g.Uses[path] {
		use, gap := got.Use(path, i)
		original, diagnostic := want.Use(path, i)
		if !reflect.DeepEqual(use, original) || !reflect.DeepEqual(gap, diagnostic) {
			t.Fatalf("use %d: %+v, %+v", i, use, gap)
		}
	}
}

func TestArtifactInvalidReferences(t *testing.T) {
	for name, damage := range map[string]func(*viewRecord){
		"path":      func(d *viewRecord) { d.Files[0].Path = "/bad" },
		"duplicate": func(d *viewRecord) { d.Entities = append(d.Entities, d.Entities[0]) },
		"group":     func(d *viewRecord) { d.Files[0].DeclarationGroups[0][0] = -1 },
		"parent":    func(d *viewRecord) { d.Files[0].Declarations[0].Parent = 10 },
		"syntax":    func(d *viewRecord) { d.Files[0].References[0].Span.End = 1 },
		"gap":       func(d *viewRecord) { d.Files[0].Uses[0].GapID = 1 },
		"target":    func(d *viewRecord) { d.Edges[0].Target = Ref{} },
		"proof":     func(d *viewRecord) { d.Edges[0].Evidence[0].Location = &SourceLocation{Path: "missing"} },
		"ordinal":   func(d *viewRecord) { d.Files[0].Occurrences[0].Ordinal = -1 },
		"edge":      func(d *viewRecord) { d.Files[0].Occurrences[0].Edges = []int{len(d.Edges)} },
		"direct":    func(d *viewRecord) { d.Files[0].Occurrences[0].Direct = &Ref{} },
	} {
		t.Run(name, func(t *testing.T) {
			g := mergedGraph(t)
			g.Index.Occurrences = make(map[string][]Occurrence)
			g.Index.Occurrences["types.ts"] = []Occurrence{{UseSite: g.Uses["types.ts"][0].UseSite, Kind: pkg.UsesType}}
			var buf bytes.Buffer
			if err := g.View().Encode(t.Context(), gob.NewEncoder(&buf)); err != nil {
				t.Fatal(err)
			}
			var d viewRecord
			if err := gob.NewDecoder(&buf).Decode(&d); err != nil {
				t.Fatal(err)
			}
			if _, err := d.restore(t.Context()); err != nil {
				t.Fatal(err)
			}
			damage(&d)
			if _, err := d.restore(t.Context()); err == nil {
				t.Fatalf("accepted invalid %s", name)
			}
		})
	}
}
