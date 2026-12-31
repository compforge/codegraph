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
	f := g.Files[path]
	f.Source = []byte("run()")
	f.LineStarts = LineStarts(f.Source)
	f.Language = "typescript"
	f.Values = &ValueFlow{}
	f.Lexical = &SymbolTable{}
	f.Calls = []Call{{Name: "run", Span: Span{End: 5}, Targets: []CallTarget{{Name: "run"}}}}
	f.TypeRelations = []TypeRelation{{Name: "Item", Module: "lib", Kind: "extends", Basis: "syntax"}}
	f.ResourceReferences = []ResourceReference{{Name: "page"}}
	g.Files[path] = f
	g.Reaching = map[string]ReachingDefinitions{path: {}}
	index, err := g.EmitIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := g.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(index, got.EmitIndex) || got.groups == nil || len(got.uses[path]) == 0 {
		t.Fatal("direct build and semantic view disagree")
	}
	record := got.fileRecord(path)
	want, err := record.facts()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(index.files[path], want.emitFile()) {
		t.Fatal("retained view and artifact disagree")
	}
	if !reflect.DeepEqual(g.Files[path], f) || len(f.Calls[0].Targets) != 1 || f.Declarations[0].Name != "Item" {
		t.Fatal("projecting a view changed cached facts")
	}
	f.Calls[0].Name = "changed"
	f.Declarations[0].Parent = 42
	if !reflect.DeepEqual(got.files[path], want.emitFile()) || !reflect.DeepEqual(index.files[path], want.emitFile()) {
		t.Fatal("backend retained mutable syntax")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if v, err := g.View(ctx); err != context.Canceled || v.files != nil {
		t.Fatalf("canceled projection returned view=%t err=%v", v.files != nil, err)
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
	x := NewSources(NewAnalysisScope(map[string]Facts{path: file}))
	if err := x.declareSymbols(file); err != nil {
		t.Fatal(err)
	}
	x.Nodes[ref] = Node{Node: ref.Node(), Binding: &ModuleBinding{LocalName: "run"}, Location: &at, NameLocation: &at, SignatureLocation: &at, Comments: []Comment{{Text: "comment"}}, Documentation: []Documentation{{Text: "doc"}}}
	x.AddEvidence(EdgeKey{Source: DocumentRef(path), Target: ref, Kind: pkg.Calls, Path: path, Span: at.Span}, Evidence{Location: &at, Basis: "test", Confidence: Exact})
	site := UseSite{Form: pkg.Calls, Owner: -1}
	x.Occurrences = map[string][]Occurrence{path: {{UseSite: site, Direct: &ref, Kind: pkg.Calls, Edges: []int{0}}}}
	g := &x.Result
	g.Uses = map[string][]Use{path: {{UseSite: site, Direct: &ref, Bindings: []UseBinding{{Target: ref, Evidence: Evidence{Location: &at}}}}}}
	g.Bindings = []ReferenceBinding{{Targets: []BindingTarget{{Ref: ref}}}}
	g.recordedFindings = []Finding{{Path: path}}
	v, err := g.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e := v.Node(ref)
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

	e = v.Node(DeclarationRef(path, 0))
	if e.Binding.LocalName != "run" || e.Location.Path != path || e.NameLocation.Path != path || e.SignatureLocation.Path != path || e.Comments[0].Text != "comment" || e.Documentation[0].Text != "doc" || v.File(path).Manifest().Name != "app" {
		t.Fatal("entity or source metadata shared with consumer")
	}
	u := slices.Collect(v.Uses(path))[0]
	want := DeclarationRef(path, 0)
	name, _, span := v.Syntax(u.ID(path))
	if *u.Direct != want || u.Bindings[0].Target != want || u.Bindings[0].Location.Path != path || name != "run" || v.File(path).Text(span) != name {
		t.Fatal("use changed")
	}
	if v.SymbolOf(want).Declarations[0] != want || slices.Collect(v.Bindings())[0].Targets[0].Ref != want || slices.Collect(v.Findings())[0].Path != path {
		t.Fatal("binding or finding changed")
	}
	o := slices.Collect(v.Occurrences(path))[0]
	if *o.Direct != want || o.Edges[0] != 0 || slices.Collect(v.Edge(o.Edges[0]).Evidence())[0].Location.Path != path {
		t.Fatal("navigation or proof changed")
	}
}

// +case=Parallel calls share both endpoints and keep their own site and proof
// in both traversal directions.
// +link=component://docs/resource.md#图视图与邻接索引
func TestSemanticGraphTraversal(t *testing.T) {
	from, to, isolated := DeclarationRef("a.go", 0), DeclarationRef("b.go", 0), DocumentRef("empty.go")
	x := NewSources(AnalysisScope{})
	for _, key := range []Ref{from, to, isolated} {
		x.Nodes[key] = Node{Node: key.Node()}
	}
	for i, kind := range []pkg.RelationKind{pkg.Calls, pkg.Calls, pkg.Reads} {
		span := Span{Start: i * 2, End: i*2 + 1}
		proof := Evidence{Basis: "binding", Confidence: Exact, Location: &SourceLocation{Path: from.Path, Span: span}}
		x.AddEvidence(EdgeKey{Source: from, Target: to, Kind: kind, Path: from.Path, Span: span}, proof)
	}
	result := &x.Result
	v, err := result.EmitIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	keys := slices.Collect(v.Nodes())
	if len(keys) != 3 || !slices.Contains(keys, isolated) || v.Node(from).Key() != from {
		t.Fatal(keys)
	}
	out, in := slices.Collect(v.Outgoing(from)), slices.Collect(v.Incoming(to))
	if len(out) != 3 || !reflect.DeepEqual(out, in) {
		t.Fatal(out, in)
	}
	for i, e := range out {
		if e.SourceKey() != from || e.TargetKey() != to || e.Kind != x.Edges[i].RelationKind || e.Span.Start != 2*i || e.Confidence != Exact {
			t.Fatal(e)
		}
		proofs := slices.Collect(e.Evidence())
		if len(proofs) != 1 || proofs[0].Location.Span != e.Span {
			t.Fatal(proofs)
		}
		proofs[0].Location.Path = "edited"
	}
	for e := range v.Incoming(to) {
		if e.Span.Start != 0 || slices.Collect(e.Evidence())[0].Location.Path != from.Path {
			t.Fatal(e)
		}
		break
	}
	if len(slices.Collect(v.Outgoing(to))) != 0 || len(slices.Collect(v.Incoming(from))) != 0 || len(slices.Collect(v.Outgoing(Ref{}))) != 0 {
		t.Fatal("unexpected reverse or unknown endpoint")
	}
}
