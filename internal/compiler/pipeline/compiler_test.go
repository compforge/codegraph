package pipeline

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/frontend/adapters"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func fixedPipeline(pipeline extension.Pipeline) func() extension.Pipeline {
	return func() extension.Pipeline { return pipeline }
}

// +case=The reference capacity hint reserves storage only when the first binding is written.
// +link=component://docs/resource.md#名称绑定与表达式求解
func TestReferenceBindingAllocation(t *testing.T) {
	f := ir.Facts{Path: "a", References: []ir.Reference{{Name: "x", Owner: -1}}}
	g := ir.NewSources(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}))
	c := Config{BindingCapacity: 8}.start(extension.Input{Graph: g})
	if c.Bindings != nil {
		t.Fatal("allocated reference bindings before binding")
	}
	if err := c.Bind(f, 0, ir.ReferenceBinding{Reason: "name_not_bound"}, 0); err != nil {
		t.Fatal(err)
	}
	if len(c.Bindings) != 1 || cap(c.Bindings) < 8 {
		t.Fatal(len(c.Bindings), cap(c.Bindings))
	}
}

// +case=Structure-only compilation never initializes a language analysis.
// +link=component://docs/compiler/pipeline.md
func TestStructureWithoutAnalysis(t *testing.T) {
	scope := ir.NewAnalysisScope(map[string]ir.Facts{"app.ts": {Path: "app.ts", Language: "typescript"}})
	config := Config{Limits: ir.Limits{Entities: 10, Relations: 10, Evidence: 10}}
	lookup := func(string) adapters.Adapter {
		return adapters.Adapter{Pipeline: func() extension.Pipeline { t.Fatal("initialized analysis during O0"); return extension.Pipeline{} }}
	}
	input, _ := frontend.Registry(lookup).Prepare(ir.NewSources(scope), ir.AnalysisPlan{StructureOnly: true})
	g, err := config.compile(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	checkResolutionReleased(t, g)
	if g.Discovery != nil {
		t.Fatal("allocated discovery inputs at O0")
	}
}

// +case=Preparation applies the language rules even without call passes and
// selects references in documents without a language pipeline.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func TestDiscoveryWithoutCallPasses(t *testing.T) {
	files := map[string]ir.Facts{
		"a": {Path: "a", Language: "typed", References: []ir.Reference{{Name: "Item", Owner: -1}}},
		"b": {Path: "b", Language: "plain", References: []ir.Reference{{Name: "value", Owner: -1}}},
	}
	rules := ir.DiscoveryRules{TypeOnlyDeclarations: true}
	config := Config{
		Limits: ir.Limits{Entities: 10, Relations: 10, Evidence: 10},
	}
	lookup := func(lang string) adapters.Adapter {
		if lang == "typed" {
			return adapters.Adapter{Pipeline: fixedPipeline(extension.Pipeline{DiscoveryRules: rules})}
		}
		return adapters.Adapter{}
	}
	input, _ := frontend.Registry(lookup).Prepare(ir.NewSources(ir.NewAnalysisScope(files)), ir.AnalysisPlan{})
	g, err := config.Begin(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]ir.DiscoveryRules{"a": rules, "b": {}} {
		in := g.Discovery[path]
		if in == nil || in.Rules != want || len(in.References) != 1 || !in.References[0].Included || len(g.Uses[path]) != 0 {
			t.Fatalf("%s: unexpected discovery inputs %+v", path, in)
		}
	}
	if err := Finish(t.Context(), g, config.Limits, SemanticIR); err != nil {
		t.Fatal(err)
	}
	if len(g.Discovery) != 0 || len(g.Uses["a"]) != 1 || len(g.Uses["b"]) != 1 {
		t.Fatal("discovery did not consume both documents")
	}
}

// A synthetic language participates through the same contracts as built-ins.
// Its out-of-line member is visible to both languages after the receivers pass.
func TestLanguageStagesAndSharedMembership(t *testing.T) {
	files := map[string]ir.Facts{
		"a.probe": {Path: "a.probe", Language: "alpha", Declarations: []ir.Declaration{
			{Name: "N", Kind: "namespace", Parent: -1, Span: ir.Span{End: 30}}, {Name: "C", Kind: "class", Parent: 0, Span: ir.Span{Start: 2, End: 20}},
		}},
		"b.probe": {Path: "b.probe", Language: "beta", Declarations: []ir.Declaration{
			{Name: "run", Kind: "method", Parent: -1, Receiver: "C"},
		}},
	}
	for p, f := range files {
		key := ir.NamespaceKey{Language: f.Language, Kind: pkg.Package, Name: f.Language, Anchor: p}
		f.Namespace = key.Declare(f.Language, ir.Span{}, "source_namespace")
		files[p] = f
	}
	owner, member := ir.DeclarationRef("a.probe", 1), ir.DeclarationRef("b.probe", 0)
	var events []string
	lookup := func(name string) adapters.Adapter {
		run := func(id string) extension.Pass {
			return extension.Pass{Name: id, Run: func(ctx context.Context, g *ir.Graph, paths []string, _ int) error {
				events = append(events, id+":"+name)
				if len(paths) != 1 || g.Scope.Files[paths[0]].Language != name || len(g.Roots) != 2 {
					t.Fatal("missing language scope or shared organization")
				}
				if id == "receivers" && name == "beta" {
					g.AddEvidence(
						ir.EdgeKey{Source: owner, Target: member, Kind: "contains", Path: "b.probe"},
						ir.Evidence{Confidence: "exact", Basis: "receiver_declaration"},
					)
				}
				if id == "contracts" {
					methods := g.Resolution.Hierarchy
					found, err := methods.Lookup(ctx, []ir.BindingTarget{{Ref: owner, Confidence: ir.Exact}}, "run", func(ir.Ref) bool { return true }, 2)
					if err != nil || len(found) != 1 || found[0].Ref != member {
						t.Fatalf("method lookup did not use shared membership: %v %v", found, err)
					}
					if got := g.Namespace(owner).Members("run"); !reflect.DeepEqual(got, []ir.Ref{member}) {
						t.Fatalf("receiver member unavailable: %v", got)
					}
				}
				return nil
			}}
		}
		pipeline := extension.Pipeline{
			Prepare:      []extension.Pass{run("prepare")},
			Link:         []extension.Pass{run("receivers")},
			Bind:         []extension.Pass{run("contracts"), run("custom " + name)},
			PrepareCalls: []extension.Pass{run("calls")},
		}
		return adapters.Adapter{
			Organizer: func(ctx context.Context, x *ir.Graph, paths []string) error {
				events = append(events, "organize:"+name)
				if len(x.Roots) != 2 || len(paths) != 1 {
					t.Fatal("missing roots before organization")
				}
				return nil
			},
			Pipeline: fixedPipeline(pipeline),
		}
	}
	model, err := buildFixture(context.Background(), ir.NewAnalysisScope(files), 20, 20, 100, lookup)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"organize:alpha", "organize:beta", "prepare:alpha", "prepare:beta",
		"receivers:alpha", "receivers:beta", "contracts:alpha", "custom alpha:alpha",
		"contracts:beta", "custom beta:beta", "calls:alpha", "calls:beta",
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("pass barriers: %v", events)
	}
	ns := ir.DeclarationRef("a.probe", 0)
	if got := model.Namespace(model.Roots["a.probe"]).Members("N"); !reflect.DeepEqual(got, []ir.Ref{ns}) {
		t.Fatalf("declared namespace membership: %v", got)
	}
	if got := model.Namespace(ns).Members("C"); !reflect.DeepEqual(got, []ir.Ref{owner}) {
		t.Fatalf("class membership: %v", got)
	}
	if len(model.Namespace(ir.DocumentRef("a.probe")).Members("N")) != 0 {
		t.Fatal("source ownership became semantic containment")
	}
}

type unitState struct{ released bool }

func (s *unitState) Release() { s.released = true }

// +case=Even an interruption before the final adapter pass releases unit state.
// +link=component://docs/resource.md#计算与释放契约
func TestStageFailureAndBudgetReturnNoIndex(t *testing.T) {
	failure := errors.New("adapter failed")
	files := map[string]ir.Facts{"x": {Path: "x", Language: "probe", Declarations: []ir.Declaration{{Name: "f", Kind: "function", Parent: -1}}}}
	for _, id := range []string{"organize", "prepare", "link", "bind", "calls", "cancel", "nodes", "edges"} {
		t.Run(id, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			nodes, edges := 10, 10
			expected := failure
			if id == "nodes" {
				nodes = 1
				expected = ir.ErrEntityLimit
			}
			if id == "edges" {
				edges = 0
				expected = ir.ErrEdgeLimit
			}
			if id == "cancel" {
				cancel()
				expected = context.Canceled
			}
			state := &unitState{}
			lookup := func(string) adapters.Adapter {
				fail := []extension.Pass{{Name: "probe step", Run: func(context.Context, *ir.Graph, []string, int) error { return failure }}}
				pipeline := map[string]extension.Pipeline{
					"prepare": {Prepare: fail},
					"link":    {Link: fail},
					"bind":    {Bind: fail},
					"calls":   {PrepareCalls: fail},
				}[id]
				pipeline.State = state
				return adapters.Adapter{
					Organizer: func(context.Context, *ir.Graph, []string) error {
						if id == "organize" {
							return failure
						}
						return nil
					},
					Pipeline: fixedPipeline(pipeline),
				}
			}
			index, err := buildFixture(ctx, ir.NewAnalysisScope(files), nodes, edges, 100, lookup)
			if !state.released {
				t.Fatal("failed compilation retained adapter state")
			}
			if id == "bind" && (err == nil || !strings.Contains(err.Error(), "binding and inference: probe step: probe: adapter failed")) {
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
	files := map[string]ir.Facts{
		"a.probe": {Path: "a.probe", Language: "alpha", Declarations: []ir.Declaration{
			{Name: "N", Kind: "namespace", Parent: -1, Span: ir.Span{End: 30}},
			{Name: "C", Kind: "class", Parent: -1},
		}},
		"b.probe": {Path: "b.probe", Language: "beta"},
	}
	root := ir.DeclarationRef("a.probe", 0)
	a, b := files["a.probe"], files["b.probe"]
	a.Namespace = &ir.NamespaceDeclaration{Root: root}
	b.Namespace = ir.NamespaceKey{Language: "beta", Kind: pkg.Module, Name: "B", Anchor: b.Path}.Declare("B", ir.Span{Start: 2, End: 4}, "source_namespace")
	files[a.Path], files[b.Path] = a, b
	child := b.Namespace.Root
	lookup := func(name string) adapters.Adapter {
		return adapters.Adapter{Organizer: func(ctx context.Context, x *ir.Graph, paths []string) error {
			if name == "alpha" {
				x.AddEvidence(ir.EdgeKey{Source: root, Target: child, Kind: pkg.Contains, Path: a.Path}, ir.Evidence{})
			}
			return nil
		}}
	}
	model, err := buildFixture(context.Background(), ir.NewAnalysisScope(files), 6, 9, 100, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if len(model.Nodes) != 6 {
		t.Fatalf("namespace view duplicated entities: %v", model.Nodes)
	}
	ns := model.Namespace(root)
	if !reflect.DeepEqual(ns.Members("C"), []ir.Ref{ir.DeclarationRef("a.probe", 1)}) || !reflect.DeepEqual(ns.Members("B"), []ir.Ref{child}) {
		t.Fatalf("declared and synthetic members diverged: %v %v", ns.Members("C"), ns.Members("B"))
	}
	if len(ns.Members("N")) != 0 {
		t.Fatal("semantic root contains itself")
	}
	sourceSites := func(owner ir.Ref) []ir.Edge {
		var sites []ir.Edge
		for _, e := range model.Edges {
			if e.RelationKind == "declares" && e.Target == owner {
				sites = append(sites, e)
			}
		}
		return sites
	}
	if contributions := sourceSites(root); len(contributions) != 1 || contributions[0].Path != "a.probe" {
		t.Fatalf("lost declared namespace provenance: %v", contributions)
	}
	if len(sourceSites(child)) != 1 || len(model.Namespace(child).Members("C")) != 0 {
		t.Fatal("empty module inherited ancestor members")
	}
	roots := map[ir.Ref]ir.Ref{}
	for _, e := range model.Edges {
		if e.RelationKind == "in_namespace" {
			roots[e.Source] = e.Target
			if e.Target == root && e.Span != (ir.Span{End: 30}) || e.Target == child && e.Span != (ir.Span{Start: 2, End: 4}) {
				t.Fatal("lost namespace declaration span", e)
			}
		}
		if e.RelationKind == "contains" && e.Source.IsDocument() {
			t.Fatal("source material became a member owner")
		}
	}
	if roots[ir.DocumentRef("a.probe")] != root || roots[ir.DocumentRef("b.probe")] != child {
		t.Fatal("document roots not published", roots)
	}
}

func TestRelationAndEvidenceBudgetsAreSeparate(t *testing.T) {
	files := map[string]ir.Facts{"a": {Path: "a", Language: "fixture"}, "b": {Path: "b", Language: "fixture"}}
	imports := func(_ context.Context, g *ir.Graph, _ []string, limit int) error {
		if limit < 2 {
			return ir.ErrEvidenceLimit
		}
		e := ir.EdgeProof{
			Key:      ir.EdgeKey{Source: ir.DocumentRef("a"), Target: ir.DocumentRef("b"), Kind: "imports", Path: "a"},
			Evidence: ir.Evidence{Basis: "first", Confidence: "constrained"},
		}
		other := e
		other.Evidence.Basis = "second"
		return g.RecordRelations([]ir.EdgeProof{e, other}, nil)
	}
	checks := 0
	check := func(_ context.Context, _ *ir.Graph, _ []string, limit int) error {
		checks++
		if limit != 0 {
			t.Fatalf("stale evidence allowance %d", limit)
		}
		return nil
	}
	lookup := func(string) adapters.Adapter {
		return adapters.Adapter{Pipeline: fixedPipeline(extension.Pipeline{Link: []extension.Pass{
			{Name: "imports", Run: imports},
			{Name: "check allowance", Run: check},
		}})}
	}
	model, err := buildFixture(context.Background(), ir.NewAnalysisScope(files), 3, 1, 2, lookup)
	if err != nil || len(model.Edges) != 1 || model.EvidenceCount != 2 {
		t.Fatal(model, err)
	}
	if _, err := buildFixture(context.Background(), ir.NewAnalysisScope(files), 3, 1, 1, lookup); err == nil {
		t.Fatal("evidence budget ignored")
	}
	if checks != 1 {
		t.Fatalf("expected the second step only on success, ran %d times", checks)
	}
}

// +case=A language can consume facts from other languages without running any binding pass.
// +link=component://docs/compiler/README.md
func TestCallPreparationOnlyAdapter(t *testing.T) {
	files := map[string]ir.Facts{
		"a": {Path: "a", Language: "consumer"},
		"b": {Path: "b", Language: "producer"},
	}
	source, target := ir.DocumentRef("b"), ir.DocumentRef("a")
	var observed bool
	lookup := func(lang string) adapters.Adapter {
		if lang == "producer" {
			return adapters.Adapter{Pipeline: fixedPipeline(extension.Pipeline{Link: []extension.Pass{{Name: "imports", Run: func(_ context.Context, g *ir.Graph, _ []string, _ int) error {
				g.AddEvidence(
					ir.EdgeKey{Source: source, Target: target, Kind: "imports", Path: "b"},
					ir.Evidence{Basis: "fixture", Confidence: ir.Exact},
				)
				return nil
			}}}})}
		}
		return adapters.Adapter{Pipeline: fixedPipeline(extension.Pipeline{PrepareCalls: []extension.Pass{{Name: "calls", Run: func(_ context.Context, g *ir.Graph, paths []string, _ int) error {
			observed = reflect.DeepEqual(paths, []string{"a"}) && reflect.DeepEqual(importTargets(g, source), []ir.Ref{target})
			return nil
		}}}})}
	}
	if _, err := buildFixture(t.Context(), ir.NewAnalysisScope(files), 5, 5, 5, lookup); err != nil || !observed {
		t.Fatalf("observed=%v err=%v", observed, err)
	}
}

func buildFixture(ctx context.Context, scope ir.AnalysisScope, nodes, edges, evidence int, lookup frontend.Registry) (*ir.Graph, error) {
	config := Config{Limits: ir.Limits{Entities: nodes, Relations: edges, Evidence: evidence}}
	input, _ := lookup.Prepare(ir.NewSources(scope), ir.AnalysisPlan{})
	return config.compile(ctx, input)
}

func (a Config) compile(ctx context.Context, input extension.Input) (*ir.Graph, error) {
	g, err := a.Begin(ctx, input)
	if err != nil {
		return nil, err
	}
	return g, Finish(ctx, g, a.Limits, SemanticIR)
}

// +case=An adapter can compose module lookup and argument binding without
// registering a language in the pipeline. A consumer cannot precede lookup.
// +link=component://docs/compiler/pipeline.md#编译顺序
func TestCallOperationComposition(t *testing.T) {
	scope := ir.NewAnalysisScope(map[string]ir.Facts{"a": {Path: "a", Language: "fixture"}})
	config := Config{Limits: ir.Limits{Entities: 10, Relations: 10, Evidence: 10}}
	registry := frontend.Registry(func(string) adapters.Adapter {
		return adapters.Adapter{Pipeline: fixedPipeline(extension.Pipeline{Calls: []ir.CallOperation{ir.ResolveModule, ir.BindArguments}})}
	})
	input, _ := registry.Prepare(ir.NewSources(scope), ir.AnalysisPlan{})
	g, err := config.Begin(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Resolution.Inputs.Plans) != 1 || !reflect.DeepEqual(g.Resolution.Inputs.Plans[0].Operations, input.Units[0].Pipeline.Calls) {
		t.Fatalf("call plans=%v", g.Resolution.Inputs.Plans)
	}
	if err := Finish(t.Context(), g, config.Limits, SemanticIR); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g.Resolution.Inputs, ir.CallInputs{}) {
		t.Fatal("retained call inputs")
	}
	input, _ = registry.Prepare(ir.NewSources(scope), ir.AnalysisPlan{})
	input.Units[0].Pipeline.Calls = []ir.CallOperation{ir.BindArguments}
	if _, err := config.Begin(t.Context(), input); err == nil || !strings.Contains(err.Error(), "fixture") {
		t.Fatalf("invalid plan error=%v", err)
	}
}

// +case=The checkpoint needs value flow. Discovery only needs the resolved
// calls. Cancellation also releases the working copy and preserves the input.
// +link=component://docs/resource.md#计算与释放契约
func TestCallResolutionLifetime(t *testing.T) {
	const path = "app.ts"
	for _, canceled := range []bool{false, true} {
		c := startProgram(t, map[string]string{path: "class Task { save() {} } function run(t: Task) { const f = t.save; f() }"})
		original := c.Scope.Files
		values := original[path].Values
		if err := c.run(t.Context(), c.preparationPhases()); err != nil {
			t.Fatal(err)
		}
		c.FinishPreparation()
		if !reflect.DeepEqual(c.Preparation, ir.Preparation{}) || len(c.Resolution.Inputs.Plans) == 0 {
			t.Fatal("invalid state at checkpoint")
		}
		if !reflect.DeepEqual(c.Classification, ir.CallClassification{}) || len(c.Selections) == 0 || len(c.Calls[path]) != 1 || c.Calls[path][0].Callee == nil {
			t.Fatal("expected selected member and bound call without classification indexes")
		}
		if values == nil || c.Scope.Files[path].Values == nil || len(c.Reaching) == 0 {
			t.Fatal("missing value flow or reaching definitions before resolution")
		}
		phases := c.resolutionPhases()
		var dump strings.Builder
		ctx, cancel := context.WithCancel(WithDebug(t.Context(), pkg.CompilerDebug{VerifyPhases: true, Dump: &dump}))
		if canceled {
			cancel()
		}
		err := c.run(ctx, phases[:1])
		cancel()
		var want error
		if canceled {
			want = context.Canceled
		}
		if !errors.Is(err, want) {
			t.Fatalf("resolution returned %v, want %v", err, want)
		}
		checkResolutionReleased(t, c.Graph)
		c.FinishResolution()
		if original[path].Values != values || len(values.Values) == 0 {
			t.Fatal("released the caller's extraction facts")
		}
		if !canceled {
			if !strings.Contains(dump.String(), " select known=true") || !strings.Contains(dump.String(), ` call "f"`) {
				t.Fatalf("missing resolution evidence before release: %s", dump.String())
			}
			if err := c.run(t.Context(), phases[1:]); err != nil {
				t.Fatal(err)
			}
			calls := callUses(c.Graph, path)
			if len(calls) != 1 || len(calls[0].Bindings) != 1 || c.Nodes[calls[0].Bindings[0].Target].Name != "save" {
				t.Fatalf("discovery lost the selected method: %+v", calls)
			}
		}
	}
}

func checkResolutionReleased(t *testing.T, g *ir.Graph) {
	t.Helper()
	for ref, n := range g.Nodes {
		if n.Summary != nil {
			t.Fatalf("%v retained return evidence", ref)
		}
	}
	if !reflect.DeepEqual(g.Resolution, ir.CallResolution{}) || g.Selections != nil || g.Reaching != nil {
		t.Fatal("retained call resolution state")
	}
	for path, file := range g.Scope.Files {
		if file.Values != nil || g.Files[path].Values != nil {
			t.Fatalf("%s retained value flow", path)
		}
	}
}
