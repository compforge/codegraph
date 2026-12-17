package compiler

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/pass"
	"github.com/compforge/codegraph/internal/language/adapters"
	"github.com/compforge/codegraph/internal/semantic"
)

type organizerFunc func(context.Context, semantic.BuildScope) (semantic.Organization, error)

func (f organizerFunc) Organize(c context.Context, s semantic.BuildScope) (semantic.Organization, error) {
	return f(c, s)
}

// A synthetic language participates through the same contracts as built-ins.
// Its out-of-line member is visible to both languages after the receivers pass.
func TestLanguageStagesAndSharedMembership(t *testing.T) {
	files := map[string]semantic.Facts{
		"a.probe": {Path: "a.probe", Language: "alpha", Declarations: []semantic.Declaration{
			{Name: "N", Kind: "namespace", Parent: -1, Span: semantic.Span{End: 30}}, {Name: "C", Kind: "class", Parent: 0, Span: semantic.Span{Start: 2, End: 20}},
		}},
		"b.probe": {Path: "b.probe", Language: "beta", Declarations: []semantic.Declaration{
			{Name: "run", Kind: "method", Parent: -1, Receiver: "C"},
		}},
	}
	owner, member := semantic.DeclarationRef("a.probe", 1), semantic.DeclarationRef("b.probe", 0)
	var events []string
	lookup := func(name string) adapters.Adapter {
		passes := pass.Set{}
		for _, id := range []pass.ID{pass.ControlFlow, pass.ReachingDefinitions, pass.ModuleTargets, pass.Exports, pass.Imports, pass.Receivers, pass.Heritage, pass.Contracts, pass.Names, pass.Signatures, pass.Callables, pass.GuardOperands, pass.TypeNarrowing, pass.Inference, pass.Members, pass.References, pass.Calls, pass.Arguments, pass.Dispatch, pass.TypeRoles} {
			passes[id] = func(_ context.Context, g *semantic.Graph, paths []string, _ int) error {
				events = append(events, string(id)+":"+name)
				if len(paths) != 1 || g.Scope.Files[paths[0]].Language != name || len(g.Index.Roots) != 2 {
					t.Fatal("missing language scope or shared organization")
				}
				if id == pass.Receivers && name == "beta" {
					g.Index.Add(semantic.Edge{Source: owner, Target: member, Kind: "contains", Path: "b.probe", Confidence: "exact", Basis: "receiver_declaration"})
				}
				if id == pass.Contracts {
					if got := g.Index.Namespace(owner).Members("run"); !reflect.DeepEqual(got, []semantic.Ref{member}) {
						t.Fatalf("receiver member unavailable: %v", got)
					}
				}
				return nil
			}
		}
		return adapters.Adapter{
			Organizer: organizerFunc(func(ctx context.Context, s semantic.BuildScope) (semantic.Organization, error) {
				events = append(events, "organize:"+name)
				p := s.Names[0]
				key := "package:" + name
				return semantic.Organization{Entities: []semantic.Entity{{Ref: semantic.SyntheticRef(key), Kind: "Package", Name: name, Language: name}}, Roots: map[string]semantic.Ref{p: semantic.SyntheticRef(key)}, Edges: []semantic.Edge{{Source: semantic.DocumentRef(p), Target: semantic.SyntheticRef(key), Kind: "declares", Path: p}}}, nil
			}),
			Passes: passes,
		}
	}
	model, err := buildFixture(context.Background(), semantic.NewBuildScope(files, ""), 20, 20, 100, lookup)
	if err != nil {
		t.Fatal(err)
	}
	index := model.Index
	want := []string{"organize:alpha", "organize:beta", "control flow:alpha", "control flow:beta", "reaching definitions:alpha", "reaching definitions:beta", "module targets:alpha", "module targets:beta", "exports:alpha", "exports:beta", "imports:alpha", "imports:beta", "receivers:alpha", "receivers:beta", "heritage:alpha", "heritage:beta", "contracts:alpha", "contracts:beta", "names:alpha", "names:beta", "signatures:alpha", "signatures:beta", "callables:alpha", "callables:beta", "guard operands:alpha", "guard operands:beta", "type narrowing:alpha", "type narrowing:beta", "inference:alpha", "inference:beta", "members:alpha", "members:beta", "references:alpha", "references:beta", "calls:alpha", "calls:beta", "arguments:alpha", "arguments:beta", "dispatch:alpha", "dispatch:beta", "type roles:alpha", "type roles:beta"}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("pass barriers: %v", events)
	}
	ns := semantic.DeclarationRef("a.probe", 0)
	if got := index.Namespace(semantic.SyntheticRef("package:alpha")).Members("N"); !reflect.DeepEqual(got, []semantic.Ref{ns}) {
		t.Fatalf("declared namespace membership: %v", got)
	}
	if got := index.Namespace(ns).Members("C"); !reflect.DeepEqual(got, []semantic.Ref{owner}) {
		t.Fatalf("class membership: %v", got)
	}
	if len(index.Namespace(semantic.DocumentRef("a.probe")).Members("N")) != 0 {
		t.Fatal("source ownership became semantic containment")
	}
	methods := model.Hierarchy
	found, err := methods.Lookup(context.Background(), []semantic.BindingTarget{{Ref: owner, Confidence: semantic.Exact}}, "run", func(semantic.Ref) bool { return true }, 2)
	if err != nil || len(found) != 1 || found[0].Ref != member {
		t.Fatalf("method lookup did not use shared membership: %v %v", found, err)
	}
}

func TestStageFailureAndBudgetReturnNoIndex(t *testing.T) {
	failure := errors.New("adapter failed")
	files := map[string]semantic.Facts{"x": {Path: "x", Language: "probe", Declarations: []semantic.Declaration{{Name: "f", Kind: "function", Parent: -1}}}}
	for _, id := range []string{"organize", "module targets", "control flow", "reaching definitions", "exports", "imports", "receivers", "heritage", "contracts", "names", "signatures", "callables", "guard operands", "type narrowing", "inference", "members", "references", "calls", "arguments", "dispatch", "type roles", "cancel", "nodes", "edges"} {
		t.Run(id, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			nodes, edges := 10, 10
			expected := failure
			if id == "nodes" {
				nodes = 1
				expected = semantic.ErrEntityLimit
			}
			if id == "edges" {
				edges = 0
				expected = semantic.ErrEdgeLimit
			}
			if id == "cancel" {
				cancel()
				expected = context.Canceled
			}
			lookup := func(string) adapters.Adapter {
				return adapters.Adapter{
					Organizer: organizerFunc(func(context.Context, semantic.BuildScope) (semantic.Organization, error) {
						if id == "organize" {
							return semantic.Organization{}, failure
						}
						return semantic.Organization{}, nil
					}),
					Passes: pass.Set{pass.ID(id): func(context.Context, *semantic.Graph, []string, int) error { return failure }},
				}
			}
			index, err := buildFixture(ctx, semantic.NewBuildScope(files, ""), nodes, edges, 100, lookup)
			if id == "reaching definitions" && (err == nil || !strings.Contains(err.Error(), "flow analysis: reaching definitions: probe: adapter failed")) {
				t.Fatalf("missing phase, pass or language context: %v", err)
			}
			if index != nil || !errors.Is(err, expected) {
				t.Fatalf("index=%v error=%v want=%v", index, err, expected)
			}
		})
	}
}

// +case=`A declared namespace may be the semantic root; its members can be registered by a later language batch`
func TestDeclaredNamespaceRootAndLaterOrganization(t *testing.T) {
	files := map[string]semantic.Facts{
		"a.probe": {Path: "a.probe", Language: "alpha", Declarations: []semantic.Declaration{
			{Name: "N", Kind: "namespace", Parent: -1, Span: semantic.Span{End: 30}},
			{Name: "C", Kind: "class", Parent: -1},
		}},
		"b.probe": {Path: "b.probe", Language: "beta"},
	}
	root, child := semantic.DeclarationRef("a.probe", 0), semantic.SyntheticRef("module:b")
	lookup := func(name string) adapters.Adapter {
		return adapters.Adapter{Organizer: organizerFunc(func(context.Context, semantic.BuildScope) (semantic.Organization, error) {
			if name == "alpha" {
				return semantic.Organization{Roots: map[string]semantic.Ref{"a.probe": root}, Edges: []semantic.Edge{
					{Source: root, Target: child, Kind: "contains", Path: "a.probe"},
				}}, nil
			}
			return semantic.Organization{Entities: []semantic.Entity{{Ref: child, Kind: "Module", Name: "B", Language: name}}, Roots: map[string]semantic.Ref{"b.probe": child}, Edges: []semantic.Edge{
				{Source: semantic.DocumentRef("b.probe"), Target: child, Kind: "declares", Path: "b.probe"},
			}}, nil
		})}
	}
	model, err := buildFixture(context.Background(), semantic.NewBuildScope(files, ""), 5, 9, 100, lookup)
	if err != nil {
		t.Fatal(err)
	}
	index := model.Index
	if len(index.Entities) != 5 {
		t.Fatalf("namespace view duplicated entities: %v", index.Entities)
	}
	ns := index.Namespace(root)
	if !reflect.DeepEqual(ns.Members("C"), []semantic.Ref{semantic.DeclarationRef("a.probe", 1)}) || !reflect.DeepEqual(ns.Members("B"), []semantic.Ref{child}) {
		t.Fatalf("declared and synthetic members diverged: %v %v", ns.Members("C"), ns.Members("B"))
	}
	if len(ns.Members("N")) != 0 {
		t.Fatal("semantic root contains itself")
	}
	if contributions := ns.Contributions(); len(contributions) != 1 || contributions[0].Path != "a.probe" {
		t.Fatalf("lost declared namespace provenance: %v", contributions)
	}
	if len(index.Namespace(child).Contributions()) != 1 || len(index.Namespace(child).Members("C")) != 0 {
		t.Fatal("empty module inherited ancestor members")
	}
	roots := map[semantic.Ref]semantic.Ref{}
	for _, e := range index.Edges {
		if e.Kind == "in_namespace" {
			roots[e.Source] = e.Target
		}
		if e.Kind == "contains" && e.Source.IsDocument() {
			t.Fatal("source material became a member owner")
		}
	}
	if roots[semantic.DocumentRef("a.probe")] != root || roots[semantic.DocumentRef("b.probe")] != child {
		t.Fatal("document roots not published", roots)
	}
}

func TestRelationAndEvidenceBudgetsAreSeparate(t *testing.T) {
	files := map[string]semantic.Facts{"a": {Path: "a", Language: "fixture"}, "b": {Path: "b", Language: "fixture"}}
	lookup := func(string) adapters.Adapter {
		return adapters.Adapter{Passes: pass.Set{pass.Imports: func(_ context.Context, g *semantic.Graph, _ []string, limit int) error {
			if limit < 2 {
				return semantic.ErrEvidenceLimit
			}
			e := semantic.Edge{Source: semantic.DocumentRef("a"), Target: semantic.DocumentRef("b"), Kind: "imports", Path: "a", Basis: "first", Confidence: "constrained"}
			other := e
			other.Basis = "second"
			return g.RecordRelations([]semantic.Edge{e, other}, nil, nil)
		}}}
	}
	model, err := buildFixture(context.Background(), semantic.NewBuildScope(files, ""), 2, 1, 2, lookup)
	if err != nil || len(model.Index.Edges) != 1 || model.Index.EvidenceCount != 2 {
		t.Fatal(model, err)
	}
	if _, err := buildFixture(context.Background(), semantic.NewBuildScope(files, ""), 2, 1, 1, lookup); err == nil {
		t.Fatal("evidence budget ignored")
	}
}

// +case=A language can consume facts from other languages without running any binding pass.
// +link=component://docs/compiler.md
func TestCallsOnlyAdapter(t *testing.T) {
	files := map[string]semantic.Facts{
		"a": {Path: "a", Language: "consumer"},
		"b": {Path: "b", Language: "producer"},
	}
	source, target := semantic.DocumentRef("b"), semantic.DocumentRef("a")
	var observed bool
	lookup := func(language string) adapters.Adapter {
		if language == "producer" {
			return adapters.Adapter{Passes: pass.Set{pass.Imports: func(_ context.Context, g *semantic.Graph, _ []string, _ int) error {
				g.Index.Add(semantic.Edge{Source: source, Target: target, Kind: "imports", Path: "b", Basis: "fixture", Confidence: semantic.Exact})
				return nil
			}}}
		}
		return adapters.Adapter{Passes: pass.Set{pass.Calls: func(_ context.Context, g *semantic.Graph, paths []string, _ int) error {
			observed = reflect.DeepEqual(paths, []string{"a"}) && reflect.DeepEqual(g.Index.ImportTargets(source), []semantic.Ref{target})
			return nil
		}}}
	}
	if _, err := buildFixture(t.Context(), semantic.NewBuildScope(files, ""), 5, 5, 5, lookup); err != nil || !observed {
		t.Fatalf("observed=%v err=%v", observed, err)
	}
}

func buildFixture(ctx context.Context, scope semantic.BuildScope, nodes, edges, evidence int, lookup Lookup) (*semantic.Graph, error) {
	config := Config{Limits: semantic.Limits{Entities: nodes, Relations: edges, Evidence: evidence}, Lookup: lookup}
	return config.Compile(ctx, scope)
}
