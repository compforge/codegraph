package ir

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// +case=A retained view keeps exactly the syntax of the durable artifact.
// Neither retaining nor publishing may erase the original file's analysis inputs.
// +link=component://docs/ir/README.md#事实的生命周期
func TestRetainedView(t *testing.T) {
	g := mergedGraph(t)
	const path = "types.ts"
	f := g.Index.Files[path]
	f.Source = []byte("run()")
	f.LineStarts = LineStarts(f.Source)
	f.Language = "typescript"
	f.Values = &ValueFlow{}
	f.Lexical = &SymbolTable{}
	f.Calls = []Call{{Name: "run", Span: Span{End: 5}, Targets: []CallTarget{{Name: "run"}}}}
	f.TypeRelations = []TypeRelation{{Name: "Item", Module: "lib", Kind: "extends", Basis: "syntax"}}
	f.ResourceReferences = []ResourceReference{{Name: "page"}}
	g.Index.Files[path] = f
	g.Index.Reaching = map[string]ReachingDefinitions{path: {}}
	publication := g.PublicationView()
	if !reflect.DeepEqual(publication.index, &Index{Files: g.Index.Files, Entities: g.Index.Entities, Edges: g.Index.Edges, Occurrences: g.Index.Occurrences}) {
		t.Fatal("direct publication retained analysis or query indexes")
	}
	borrowed := g.View()
	if borrowed.index == g.Index || borrowed.index.Reaching != nil || borrowed.index.edgeIDs != nil {
		t.Fatal("publication holds working indexes")
	}
	if publication.index.groups != nil || borrowed.index.groups == nil || len(borrowed.uses[path]) == 0 {
		t.Fatal("query state must be confined to the full semantic view")
	}
	record := borrowed.fileRecord(path)
	want, err := record.facts()
	if err != nil {
		t.Fatal(err)
	}
	got, err := borrowed.Retain(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.index == g.Index || got.index.Reaching != nil || got.index.edgeIDs != nil {
		t.Fatal("retained analysis indexes")
	}
	if !reflect.DeepEqual(got.index.Files[path], want) || !reflect.DeepEqual(got.fileRecord(path), record) {
		t.Fatal("retained view and artifact disagree")
	}
	if !reflect.DeepEqual(g.Index.Files[path], f) || len(f.Calls[0].Targets) != 1 || f.Declarations[0].Name != "Item" {
		t.Fatal("retaining a view changed cached facts")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if v, err := borrowed.Retain(ctx); err != context.Canceled || v.index != nil {
		t.Fatalf("canceled retention returned view=%t err=%v", v.index != nil, err)
	}
}

// +case=A consumer can change every nested result it receives without
// changing a later consumer's target, source spelling or proof.
// +link=component://docs/ir/README.md#共享索引
func TestViewIsolatesConsumers(t *testing.T) {
	const path = "app.ts"
	ref := DeclarationRef(path, 0)
	at := SourceLocation{Path: path, Span: Span{End: 3}}
	file := Facts{Path: path, Source: []byte("run()"), LineStarts: []int{0}, Manifest: &Manifest{Name: "app"},
		Calls: []Call{{Name: "run", Span: at.Span}}, Declarations: make([]Declaration, 2), DeclarationGroups: [][]int{{0, 1}}}
	x := NewIndex(map[string]Facts{path: file})
	if err := x.declareSymbols(file); err != nil {
		t.Fatal(err)
	}
	x.Entities[ref] = Entity{Ref: ref, Binding: &ModuleBinding{LocalName: "run"}, Location: &at, NameLocation: &at, SignatureLocation: &at, Comments: []Comment{{Text: "comment"}}, Documentation: []Documentation{{Text: "doc"}}}
	x.Add(Edge{Source: DocumentRef(path), Target: ref, Kind: pkg.Calls, Path: path, Span: at.Span, Evidence: []Evidence{{Location: &at, Basis: "test", Confidence: Exact}}})
	site := UseSite{Form: pkg.Calls, Owner: -1, Direct: &ref}
	x.Occurrences = map[string][]Occurrence{path: {{UseSite: site, Kind: pkg.Calls, Edges: []int{0}}}}
	g := Result{Index: x, Uses: map[string][]Use{path: {{UseSite: site, Bindings: []UseBinding{{Target: ref, Location: &at}}}}},
		Bindings: []ReferenceBinding{{Targets: []BindingTarget{{Ref: ref}}}}, Gaps: []Gap{{Path: path}}}
	v := g.View()
	e := v.Entity(ref)
	e.Binding.LocalName = ""
	e.Location.Path, e.NameLocation.Path, e.SignatureLocation.Path = "", "", ""
	e.Comments[0].Text, e.Documentation[0].Text = "", ""
	v.File(path).Manifest().Name = ""
	v.SymbolOf(ref).Declarations[0] = Ref{}
	for b := range v.Bindings() {
		b.Targets[0].Ref = Ref{}
	}
	for u := range v.Uses(path) {
		*u.Direct = Ref{}
		u.Bindings[0].Location.Path = ""
		u.Bindings[0].Target = Ref{}
	}
	for o := range v.Occurrences(path) {
		*o.Direct = Ref{}
		o.Edges[0] = -1
	}
	for proof := range v.Edge(0).Evidence() {
		proof.Location.Path = ""
	}

	e = v.Entity(DeclarationRef(path, 0))
	if e.Binding.LocalName != "run" || e.Location.Path != path || e.NameLocation.Path != path || e.SignatureLocation.Path != path || e.Comments[0].Text != "comment" || e.Documentation[0].Text != "doc" || v.File(path).Manifest().Name != "app" {
		t.Fatal("entity or source metadata shared with consumer")
	}
	u := slices.Collect(v.Uses(path))[0]
	want := DeclarationRef(path, 0)
	name, _, span := v.Syntax(path, u.UseSite)
	if *u.Direct != want || u.Bindings[0].Target != want || u.Bindings[0].Location.Path != path || name != "run" || v.File(path).Text(span) != name {
		t.Fatal("use changed")
	}
	if v.SymbolOf(want).Declarations[0] != want || slices.Collect(v.Bindings())[0].Targets[0].Ref != want || slices.Collect(v.Gaps())[0].Path != path {
		t.Fatal("binding or gap changed")
	}
	o := slices.Collect(v.Occurrences(path))[0]
	if *o.Direct != want || o.Edges[0] != 0 || slices.Collect(v.Edge(o.Edges[0]).Evidence())[0].Location.Path != path {
		t.Fatal("navigation or proof changed")
	}
}
