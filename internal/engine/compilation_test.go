package engine

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/backend/inspect"
	"github.com/compforge/codegraph/internal/backend/selection"
	"github.com/compforge/codegraph/internal/compiler/pipeline"
	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/frontend"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case:id=publication_budget,desc=`Many source uses fit a small selected graph without allocating Reference nodes`
func TestPublicationBudgetExcludesUnselectedUses(t *testing.T) {
	ctx := context.Background()
	doc := Document{Path: "app.ts", Content: []byte("function run() {}\nfunction handle() {\n" + strings.Repeat("run();\n", 100) + "}\n")}
	full, _, err := Analyze(ctx, "full", []Document{doc}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	policy := AnalysisAdmission()
	graph, report, err := Analyze(ctx, "analysis", []Document{doc}, Options{Admission: policy, Resources: ResourcePolicy{MaxNodes: 5}})
	if err != nil {
		t.Fatal(err)
	}
	if report.Publication.References != 0 || report.Analysis.Uses < 100 || len(full.Nodes()) <= 100 || len(graph.Nodes()) > 5 {
		t.Fatalf("unexpected work: %+v", report)
	}
	for _, node := range graph.Nodes() {
		if node.Kind.IsOccurrence() {
			t.Fatal("unselected use was materialized")
		}
	}
	if _, _, err := Analyze(ctx, "full", []Document{doc}, Options{Resources: ResourcePolicy{MaxNodes: 5}}); !errors.Is(err, ErrBuildBudget) {
		t.Fatalf("full graph should exhaust publication: %v", err)
	}
}

// +case:id=analysis_budget_atomicity,desc=`Every analysis and selection budget fails without replacing a previous graph`
func TestAnalysisBudgetsPreservePublication(t *testing.T) {
	doc := Document{Path: "app.ts", Content: []byte("function run(){}\nfunction handle(){const local=run();run();return local.field;}\n")}
	for _, tc := range []struct {
		name   string
		limits AnalysisLimits
		stage  string
	}{
		{"Entities", AnalysisLimits{Entities: 1}, "analysis"},
		{"Uses", AnalysisLimits{Uses: 1}, "analysis"},
		{"Relations", AnalysisLimits{Relations: 1}, "analysis"},
		{"Evidence", AnalysisLimits{Evidence: 1}, "analysis"},
		{"TypeSteps", AnalysisLimits{TypeSteps: 1}, "analysis"},
		{"SelectionSteps", AnalysisLimits{SelectionSteps: 1}, "selection"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := NewBatch("budget", Options{Admission: AnalysisAdmission(), Resources: ResourcePolicy{Analysis: tc.limits}})
			if err != nil {
				t.Fatal(err)
			}
			old := b.Result()
			_, err = b.addDocumentsSync(context.Background(), doc)
			var budget *BuildBudgetError
			if !errors.As(err, &budget) || !errors.Is(err, ErrBuildBudget) || budget.Stage != tc.stage || budget.Resource != tc.name {
				t.Fatalf("wrong failure: %v", err)
			}
			if b.Result() != old || len(b.sources.Nodes) != 0 || len(b.sources.Files) != 0 {
				t.Fatal("failed stage changed the admitted documents or publication")
			}
		})
	}
}

func TestSelectionAndEmissionLeaveSemanticFactsUnchanged(t *testing.T) {
	ctx := context.Background()
	extractor := newTestExtractor(t, nil)
	facts := extractTestFacts(t, extractor, "app.ts", "function run(){}\nfunction handle(){const local=run();return local;}")
	scope := ir.NewAnalysisScope(map[string]ir.Facts{"app.ts": *facts.raw})
	config := pipeline.Config{Limits: ir.Limits{Entities: 1000, Relations: 1000, Evidence: 1000}}
	input, _ := frontend.Prepare(ir.NewSources(scope), ir.AnalysisPlan{})
	index := compileView(t, config, input)
	entities := map[ir.Ref]ir.Node{}
	for ref := range index.NodeInfos() {
		entities[ref] = index.Node(ref)
	}
	edges := slices.Collect(index.SourceEdges())
	bindings := append([]ir.Binding(nil), facts.raw.Lexical.Bindings...)
	opts := Options{Admission: AnalysisAdmission()}
	if err := defaults(&opts); err != nil {
		t.Fatal(err)
	}
	tags, err := NewTagMatcher(nil)
	if err != nil {
		t.Fatal(err)
	}
	var previous analysis.SelectionReport
	for i := 0; i < 10; i++ {
		selected := selection.New(index.EmitIndex, opts.Admission.selectionPolicy(), opts.Resources.Analysis.SelectionSteps)
		if err := selected.Analyze(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := emission.Emit(ctx, index.EmitIndex, selected, opts.emissionOptions(tags, scope.DocumentTags), nil); err != nil {
			t.Fatal(err)
		}
		for ref, entity := range entities {
			if !reflect.DeepEqual(index.Node(ref), entity) {
				t.Fatal("publication mutated entity", ref)
			}
		}
		if !reflect.DeepEqual(slices.Collect(index.SourceEdges()), edges) || !reflect.DeepEqual(facts.raw.Lexical.Bindings, bindings) {
			t.Fatal("publication mutated semantics")
		}
		current := analysis.SelectionReport{Steps: selected.Report.Steps}
		selected.Release()
		if i > 0 && current != previous {
			t.Fatal("selection work depends on map traversal order")
		}
		previous = current
	}
}

// +case=Only graph publication without debug readers can drop the raw
// reference table. The resolved uses must agree with the reusable snapshot.
// +link=component://docs/compiler/pipeline.md#依赖发现的输入
func TestBindingLifetimeByOutput(t *testing.T) {
	const path = "app.py"
	docs := []Document{{Path: path, Content: []byte("def work(): pass\ndef run(): work()\n")}}
	opts := Options{Level: analysis.O1}
	snapshot, err := Compile(t.Context(), "bindings", docs, opts)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Collect(snapshot.view.Bindings())
	uses := slices.Collect(snapshot.view.Uses(path))
	if len(want) == 0 || len(uses) == 0 {
		t.Fatal("missing snapshot bindings or uses")
	}
	for _, name := range []string{"publish", "verify", "dump", "trace"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			var log strings.Builder
			switch name {
			case "verify":
				ctx = pipeline.WithDebug(ctx, pkg.CompilerDebug{VerifyPhases: true})
			case "dump":
				ctx = pipeline.WithDebug(ctx, pkg.CompilerDebug{Dump: &log, DumpAfter: "dependency refinement"})
			case "trace":
				ctx = pipeline.WithDebug(ctx, pkg.CompilerDebug{Trace: &log})
			}
			b, err := newDocumentBatch("bindings", docs, opts)
			if err != nil {
				t.Fatal(err)
			}
			if err := b.stageBatch(ctx, docs); err != nil {
				t.Fatal(err)
			}
			solved, err := b.newCompilation(b.sources, b.failures).solve(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got := solved.result.Bindings; name == "publish" {
				if got != nil {
					t.Fatal("publication retained raw bindings")
				}
			} else if !reflect.DeepEqual(got, want) {
				t.Fatal("debug reader lost binding evidence")
			}
			if name == "dump" && !strings.Contains(log.String(), " bind ") {
				t.Fatal("late dump lost binding details")
			}
			if !reflect.DeepEqual(solved.result.Uses[path], uses) {
				t.Fatal("raw binding lifetime changed resolved uses")
			}
		})
	}
}

// +case=One compilation supports both navigation and dependency-only publication.
// Mutating nested values in one consumer must not affect the next consumer.
// +link=component://docs/backend/README.md#emission
func TestSemanticProjectionReplay(t *testing.T) {
	docs := []Document{
		{Path: "app.go", Content: []byte("package app\nfunc Entry(){ Work() }")},
		{Path: "lib.go", Content: []byte("package app\nfunc Work(){}")},
		{Path: "pkg/lib.py", Content: []byte("def Work(): pass\n")},
		{Path: "pkg/app.py", Content: []byte("from .lib import Work\ndef mark(fn): return fn\n@mark\ndef entry(): Work()\n")},
		{Path: "web/lib.ts", Content: []byte("export function Work(){return 1}")},
		{Path: "web/app.ts", Content: []byte("import {Work} from './lib'; export function entry(){const local=Work(); return local}")},
		{Path: "web/view.tsx", Content: []byte("import {Work} from './lib'; export function View(){return Work()}")},
		{Path: "js/lib.js", Content: []byte("export function Work(){}")},
		{Path: "js/app.js", Content: []byte("import {Work} from './lib.js'; export function entry(){Work()}")},
	}
	extractor := newTestExtractor(t, nil)
	files := map[string]ir.Facts{}
	for _, doc := range docs {
		files[doc.Path] = *extractTestFacts(t, extractor, doc.Path, string(doc.Content)).raw
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			ctx := t.Context()
			b, err := NewBatch("replay", Options{Level: level, ModulePath: "example.org/app"})
			if err != nil {
				t.Fatal(err)
			}
			plan := pipeline.Plan(level)
			scope := ir.NewAnalysisScope(files)
			scope.Resolution = b.resolution.WithGoModule(b.opts.ModulePath)
			input, _ := frontend.Prepare(ir.NewSources(scope), plan)
			input.Graph.Scope.DocumentTags = map[string][]Tag{}
			for _, doc := range docs {
				input.Graph.Scope.DocumentTags[doc.Path] = b.tagMatcher.DocumentTags(doc)
			}
			config := pipeline.Config{Limits: ir.Limits{Entities: 1000, Relations: 1000, Evidence: 1000, FlowSteps: 10000, TypeSteps: 10000}}
			index := compileView(t, config, input)
			// A call remains inspectable even when its local initializer is
			// folded and its navigation node is excluded from the graph.
			const path = "web/app.ts"
			offset := strings.Index(string(files[path].Source), "Work()")
			before := inspect.At(index, path, offset)
			if len(before) != 1 || before[0].Form != pkg.Calls || before[0].Direct == nil || len(before[0].Bindings) != 1 || before[0].Bindings[0].Target.Path != "web/lib.ts" {
				t.Fatalf("missing imported call: %+v", before)
			}
			for round, policy := range []*AdmissionPolicy{nil, AnalysisAdmission(), nil} {
				query := inspect.At(index, path, offset)
				*query[0].Direct = ir.Ref{}
				query[0].Bindings[0].Target = ir.Ref{}
				selected := selection.New(index.EmitIndex, policy.selectionPolicy(), b.opts.Resources.Analysis.SelectionSteps)
				if err := selected.Analyze(ctx); err != nil {
					t.Fatal(err)
				}
				out, err := emission.Emit(ctx, index.EmitIndex, selected, b.opts.emissionOptions(b.tagMatcher, input.Graph.Scope.DocumentTags), nil)
				selected.Release()
				if err != nil {
					t.Fatal(err)
				}
				want, report, err := Analyze(ctx, "replay", docs, Options{Level: level, ModulePath: b.opts.ModulePath, Admission: policy})
				if err != nil {
					t.Fatal(err)
				}
				publication := b.opts.publicationInput(report)
				replay, err := graph.New(ctx, out, report, publication.queryOptions(), time.Time{})
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(replay.Nodes(), want.Nodes()) || !reflect.DeepEqual(replay.Relations(), want.Relations()) || out.References != report.Publication.References {
					t.Fatalf("round %d differs from a fresh build: %d nodes, %d relations, %d references", round, len(out.Nodes), out.RelationCount(), out.References)
				}
				if round == 0 {
					for _, n := range out.Nodes {
						if len(n.Tags) > 0 {
							n.Tags[0] = "changed"
						}
						if n.Binding != nil {
							n.Binding.LocalName = "changed"
						}
						if n.Location != nil {
							n.Location.Path = "changed"
						}
					}
					for _, r := range out.Relations {
						for i := range r.Evidence {
							r.Evidence[i].Basis = "changed"
							if loc := r.Evidence[i].Location; loc != nil {
								loc.Path = "changed"
							}
						}
					}
				}
				if after := inspect.At(index, path, offset); !reflect.DeepEqual(before, after) {
					t.Fatalf("round %d changed semantic query: %+v", round, after)
				}
			}
		})
	}
}

// +case=A decorator applies to the declaration even if its name is unresolved.
// The binding points to the local definition or import with its own evidence.
// +link=component://docs/backend/README.md#emission
func TestDecoratorProjectionEvidence(t *testing.T) {
	const path = "pkg/app.py"
	const src = `from .lib import exported as remote
def local(fn): return fn
@remote
@local
@missing
def entry(): pass
`
	docs := []Document{{Path: path, Content: []byte(src)}, {Path: "pkg/lib.py", Content: []byte("def exported(fn): return fn\n")}}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := Analyze(t.Context(), "decorators", docs, Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		uses := sourceReferences(g, pkg.Decorates, "")
		want := 1 // Only the imported name crosses a document at O1.
		if level == analysis.O2 {
			want = 3
		}
		if len(uses) != want {
			t.Fatalf("%s decorator uses: %+v", level, uses)
		}
		entry := sourceItem(t, g, pkg.Function, path, "entry")
		for _, use := range uses {
			if use.Kind != pkg.DecoratorUse || use.Location == nil || src[use.Location.StartByte:use.Location.EndByte] != "@"+use.Name || level == analysis.O1 && use.Name != "remote" {
				t.Fatalf("%s decorator: %+v", level, use)
			}
			check := func(kind pkg.RelationKind, target pkg.Node, basis string) {
				t.Helper()
				edges := g.RelationsFrom(use.ID, kind)
				if len(edges) != 1 || edges[0].Target != target.ID || edges[0].Location != *use.Location || edges[0].Confidence != pkg.Exact || !reflect.DeepEqual(edges[0].Evidence, []pkg.Evidence{{Basis: basis, Confidence: pkg.Exact}}) {
					t.Fatalf("%s @%s %s to %s: %+v", level, use.Name, kind, target.Name, edges)
				}
			}
			check(pkg.Decorates, entry, "source_modifier")
			switch use.Name {
			case "remote":
				check(pkg.BindsTo, sourceItem(t, g, pkg.Import, path, "remote"), "local_import_binding")
			case "local":
				check(pkg.BindsTo, sourceItem(t, g, pkg.Function, path, "local"), "lexical_binding")
			case "missing":
				if edges := g.RelationsFrom(use.ID, pkg.BindsTo); len(edges) != 0 {
					t.Fatal(edges)
				}
			default:
				t.Fatal(use)
			}
		}
		for _, r := range g.Relations() {
			if src, _ := g.Node(r.Source); r.Kind == pkg.Decorates && src.Kind != pkg.DecoratorUse {
				t.Fatalf("unexpected decorator source: %+v", r)
			}
		}
	}
}

func TestSymbolOnlyPolicyPreservesFailureContextByPolicy(t *testing.T) {
	for _, kind := range []pkg.NodeKind{pkg.DocumentNodeKind, pkg.DirectoryNodeKind, pkg.Function} {
		b, err := NewBatch("failure", Options{Admission: &AdmissionPolicy{NodeKinds: []pkg.NodeKind{kind}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.AddFailure(Document{Path: "sub/bad.ts", Content: []byte("bad")}, errors.New("fixture failure")); err != nil {
			t.Fatal(err)
		}
		g, r, err := b.Analyze(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Gaps()) != 1 {
			t.Fatal(r)
		}
		for _, n := range g.Nodes() {
			if n.Kind != kind {
				t.Fatalf("unexpected context %s for %s", n.Kind, kind)
			}
		}
	}
}

func TestExcludedMaterialDoesNotConsumeAdmissionBudget(t *testing.T) {
	ctx := context.Background()
	docs := []Document{{Path: "node_modules/dependency.ts", Content: []byte("function dependency(){}")}, {Path: "app.ts", Content: []byte("function app(){}")}}
	for _, external := range []bool{false, true} {
		b, err := NewBatch("excluded", Options{Admission: AnalysisAdmission(), MaxDocuments: 1, MaxSourceBytes: int64(len(docs[1].Content))})
		if err != nil {
			t.Fatal(err)
		}
		if external {
			extractor := newTestExtractor(t, nil)
			for _, doc := range docs {
				facts := extractTestFacts(t, extractor, doc.Path, string(doc.Content))
				if err := b.Add(facts); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := b.Analyze(ctx); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := b.addDocumentsSync(ctx, docs...); err != nil {
				t.Fatal(err)
			}
		}
		if len(b.Report().Documents) != 1 || !hasDiagnostic(b.Report(), "excluded_material") {
			t.Fatal(b.Report())
		}
		if want := (analysis.MaterialReport{Submitted: 2, Accepted: 1, Excluded: 1}); b.Report().Materials != want {
			t.Fatalf("material outcomes = %+v, want %+v", b.Report().Materials, want)
		}
	}
}

// +case:id=material_outcomes,desc=`Scope exclusions and parse failures reconcile with submitted materials`
func TestMaterialOutcomesReconcile(t *testing.T) {
	ctx := context.Background()
	_, report, err := Analyze(ctx, "scope", []Document{
		{Path: "src/main.go", Content: []byte("package p\nfunc F(){}\n")},
		{Path: "outside.go", Content: []byte("package p\n")},
	}, Options{Scope: []string{"src"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := (analysis.MaterialReport{Submitted: 2, Accepted: 1, Excluded: 1}); report.Materials != want {
		t.Fatalf("scope outcomes = %+v, want %+v", report.Materials, want)
	}
	if !hasDiagnostic(report, "out_of_scope") {
		t.Fatal("scope diagnostic lost")
	}
	b, err := NewBatch("failed", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.AddFailure(Document{Path: "bad.go"}, errors.New("parser failed")); err != nil {
		t.Fatal(err)
	}
	_, report, err = b.Analyze(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := (analysis.MaterialReport{Submitted: 1, Failed: 1}); report.Materials != want {
		t.Fatalf("parse outcomes = %+v, want %+v", report.Materials, want)
	}
}

// +case:id=excluded_snapshot_identity,desc=`Material exclusion cannot hide changes to an admitted or staged path`
func TestExcludedMaterialPreservesSnapshotIdentity(t *testing.T) {
	ctx := context.Background()
	extractor := newTestExtractor(t, nil)
	link, err := extractor.Extract(ctx, Document{Path: "main.go", Gitlink: strings.Repeat("a", 40)})
	if err != nil {
		t.Fatal(err)
	}
	source := extractTestFacts(t, extractor, "main.go", "package p\nfunc F(){}\n")
	for _, batch := range []bool{false, true} {
		b, err := NewBatch("identity", Options{Admission: &AdmissionPolicy{ExcludedTags: []Tag{SourceTag}}})
		if err != nil {
			t.Fatal(err)
		}
		if !batch {
			if err := b.Add(link); err != nil {
				t.Fatal(err)
			}
			if _, _, err := b.Analyze(ctx); err != nil {
				t.Fatal(err)
			}
		}
		previous := b.Result()
		if batch {
			err = b.Add(link, source)
		} else {
			err = b.Add(source)
		}
		if !errors.Is(err, ErrSnapshotChanged) {
			t.Fatalf("batch=%v: want snapshot error, got %v", batch, err)
		}
		if b.Result() != previous {
			t.Fatal("rejected admission replaced the graph")
		}
		_, report, err := b.Analyze(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := analysis.MaterialReport{Submitted: 1, Accepted: 1}
		if batch {
			want = analysis.MaterialReport{}
		}
		if report.Materials != want || hasDiagnostic(report, "excluded_material") {
			t.Fatalf("rejected batch changed materials: %+v", report)
		}
	}
}

// Excluded facts are not admitted; a later eligible material owns the path outcome.
func TestAdmittedMaterialReplacesExcludedOutcome(t *testing.T) {
	ctx := context.Background()
	extractor := newTestExtractor(t, nil)
	source := extractTestFacts(t, extractor, "main.go", "package p\n")
	link, err := extractor.Extract(ctx, Document{Path: "main.go", Gitlink: strings.Repeat("a", 40)})
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewBatch("outcome", Options{Admission: &AdmissionPolicy{ExcludedTags: []Tag{SourceTag}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Add(source, link); err != nil {
		t.Fatal(err)
	}
	_, report, err := b.Analyze(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Materials != (analysis.MaterialReport{Submitted: 1, Accepted: 1}) || hasDiagnostic(report, "excluded_material") {
		t.Fatalf("stale excluded outcome: %+v", report)
	}
}

// +case:id=resolver_budget,desc=`Resolver exhaustion retains typed budget classification and the previous graph`
func TestResolverBudgetPreservesClassification(t *testing.T) {
	ctx := context.Background()
	extractor := newTestExtractor(t, nil)
	facts := extractTestFacts(t, extractor, "main.go", "package p\nfunc F(){}\nfunc G(){F();F();F();F();F();}\n")
	b, err := NewBatch("budget", Options{Resources: ResourcePolicy{Analysis: AnalysisLimits{Evidence: 8}}})
	if err != nil {
		t.Fatal(err)
	}
	previous := b.Result()
	if err := b.Add(facts); err != nil {
		t.Fatal(err)
	}
	_, _, err = b.Analyze(ctx)
	var budget *BuildBudgetError
	if !errors.Is(err, ErrBuildBudget) || !errors.As(err, &budget) {
		t.Fatalf("resolver lost budget classification: %v", err)
	}
	if budget.Stage != "analysis" || budget.Resource != "Evidence" || budget.Limit != 8 || budget.Used+budget.Adding <= budget.Limit {
		t.Fatalf("wrong resolver budget details: %+v", budget)
	}
	if b.Result() != previous {
		t.Fatal("failed resolver replaced graph")
	}
}

// +case=Rebinding the same reference with more material leaves the first snapshot unchanged.
func TestSemanticSnapshotRebinding(t *testing.T) {
	extractor := newTestExtractor(t, nil)
	src := extractTestFacts(t, extractor, "use.ts", `import { Item } from "./lib"
function get(v:Item){return v.second}`)
	lib := extractTestFacts(t, extractor, "lib.ts", `export interface Item { first:string }
export interface Item { second:number }
function local(){ interface Item { other:string } }`)
	build := func(withLib bool) ir.View {
		t.Helper()
		files := map[string]ir.Facts{"use.ts": *src.raw}
		if withLib {
			files["lib.ts"] = *lib.raw
		}
		input, _ := frontend.Prepare(ir.NewSources(ir.NewAnalysisScope(files)), ir.AnalysisPlan{})
		config := pipeline.Config{Limits: ir.Limits{Entities: 1000, Relations: 1000, Evidence: 1000}}
		return compileView(t, config, input)
	}
	find := func(m ir.View) ir.ReferenceBinding {
		t.Helper()
		for b := range m.Bindings() {
			if b.Path == "use.ts" && src.raw.References[b.Reference].Name == "second" {
				return b
			}
		}
		t.Fatal("missing member occurrence")
		return ir.ReferenceBinding{}
	}
	old := build(false)
	current := build(true)
	before, after := find(old), find(current)
	if before.Reference != after.Reference || before.State != ir.Unresolved || before.Reason != "receiver_type_unknown" || len(before.Targets) != 0 {
		t.Fatalf("old %+v", before)
	}
	if len(after.Targets) != 1 || after.Basis != "typed_member" || after.Reason != "" || after.State != ir.Candidates && after.State != ir.Bound {
		t.Fatalf("new %+v", after)
	}
	target := after.Targets[0]
	if target.Path != "lib.ts" || lib.raw.Declarations[target.Declaration].Name != "second" {
		t.Fatal(target)
	}
	var symbols []ir.Symbol
	for i, d := range lib.raw.Declarations {
		if d.Name == "Item" {
			symbols = append(symbols, current.SymbolOf(ir.DeclarationRef("lib.ts", i)))
		}
	}
	if len(symbols) != 3 || symbols[0].ID != symbols[1].ID || symbols[0].ID == symbols[2].ID || len(symbols[0].Declarations) != 2 || len(symbols[2].Declarations) != 1 {
		t.Fatalf("declaration groups: %+v", symbols)
	}
}

// +case=Each language charges the same inference budget, even when it owns the type rule.
func TestLanguageInferenceBudget(t *testing.T) {
	for _, tc := range []struct{ path, source string }{
		{"model.go", `package model
 type Item struct { Title string }
 func Load() Item { return Item{} }
 func Title() string { return Load().Title }
 `},
		{"model.ts", `interface Item { title:string }
 function title(v:Item){return v.title}`},
		{"declaration.ts", `class Item { title:string }
 export const current = new Item()
 function title(){return current.title}`},
		{"context.ts", `class Item { title:string }
 function visit(fn: (item: Item) => void) {}
 function run(){visit(x => x.title)}`},
		{"summary.ts", `class Item { title:string }
 function load(flag:boolean){if(flag)return new Item();return new Item()}
 function title(){return load(true).title}`},
		{"model.py", `class Item:
    def title(self):
        return "x"
def title(v: Item):
    return v.title()
`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			docs := []Document{{Path: tc.path, Content: []byte(tc.source)}}
			_, report, err := Analyze(t.Context(), "types", docs, Options{})
			if err != nil {
				t.Fatal(err)
			}
			steps := report.Analysis.TypeSteps
			if steps < 2 {
				t.Fatalf("no inferred candidate: %d steps", steps)
			}
			_, _, err = Analyze(t.Context(), "types", docs, Options{Resources: ResourcePolicy{Analysis: AnalysisLimits{TypeSteps: steps - 1}}})
			var budget *BuildBudgetError
			if !errors.As(err, &budget) || budget.Resource != "TypeSteps" {
				t.Fatalf("expected type budget exhaustion: %v", err)
			}
		})
	}
}

// +case=Flow work is bounded separately from expression evaluation.
func TestFlowBudget(t *testing.T) {
	docs := []Document{{Path: "app.ts", Content: []byte("function use(x: unknown, flag: boolean) { while (flag) { x = flag } return x }")}}
	_, report, err := Analyze(t.Context(), "flow", docs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	steps := report.Analysis.FlowSteps
	if steps < 2 {
		t.Fatalf("missing flow work: %d", steps)
	}
	graph, _, err := Analyze(t.Context(), "flow", docs, Options{Resources: ResourcePolicy{Analysis: AnalysisLimits{FlowSteps: steps - 1}}})
	var budget *BuildBudgetError
	if graph != nil || !errors.As(err, &budget) || budget.Resource != "FlowSteps" {
		t.Fatalf("expected flow budget exhaustion without publication, got %v, %v", graph, err)
	}
}

// +case=Supplementing a missing target must produce the same publication
// and diagnostics as supplying both files together, even at the exact limits.
// +link=component://docs/analysis.md#构建预算
func TestSupplementCapacity(t *testing.T) {
	ctx := t.Context()
	e := newTestExtractor(t, nil)
	caller := extractTestFacts(t, e, "app/caller.go", "package app\nfunc Caller(){ Target(); Missing() }\n")
	target := extractTestFacts(t, e, "app/target.go", "package app\nfunc Target(){}\n")
	full := buildTestFacts(t, "rev", Options{}, caller, target)
	want := full.Report()
	exact := Options{Resources: ResourcePolicy{MaxNodes: want.Nodes, MaxRelations: want.Relations, Analysis: AnalysisLimits{Relations: want.Analysis.Relations}}}
	for _, tc := range []struct {
		name string
		opts Options
	}{
		{"exact", exact},
		{"Relations", Options{Resources: ResourcePolicy{Analysis: AnalysisLimits{Relations: want.Analysis.Relations - 1}}}},
		{"MaxNodes", Options{Resources: ResourcePolicy{MaxNodes: want.Nodes - 1}}},
		{"MaxRelations", Options{Resources: ResourcePolicy{MaxRelations: want.Relations - 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := NewBatch("rev", tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if err := b.Add(caller); err != nil {
				t.Fatal(err)
			}
			old, before, err := b.Analyze(ctx)
			if err != nil || len(before.Gaps()) <= len(want.Gaps()) || len(want.Gaps()) == 0 {
				t.Fatalf("initial diagnostics %v, full %v, err=%v", before.Gaps(), want.Gaps(), err)
			}
			nodes, relations := old.Nodes(), old.Relations()
			if err := b.Add(target); err != nil {
				t.Fatal(err)
			}
			got, report, err := b.Analyze(ctx)
			if !reflect.DeepEqual(old.Report(), before) || !reflect.DeepEqual(old.Nodes(), nodes) || !reflect.DeepEqual(old.Relations(), relations) {
				t.Fatal("supplement mutated the previous publication")
			}
			if tc.name == "exact" {
				if err != nil || !reflect.DeepEqual(semanticReport(report), semanticReport(want)) ||
					!reflect.DeepEqual(got.Nodes(), full.Nodes()) || !reflect.DeepEqual(got.Relations(), full.Relations()) {
					t.Fatalf("supplement differs from full build: %+v vs %+v, err=%v", report, want, err)
				}
				return
			}
			var budget *BuildBudgetError
			if !errors.As(err, &budget) || budget.Resource != tc.name || budget.Used != budget.Limit || budget.Adding != 1 ||
				got != nil || b.Result() != old || !reflect.DeepEqual(report, before) {
				t.Fatalf("unexpected budget failure or publication: %v, %+v", err, report)
			}
		})
	}
}

// +case=Both dependency and navigation IDs use the final published
// endpoints. Physical location has no occurrence coordinates.
// +link=component://docs/analysis.md#统一发布三层图
func TestPublishedRelationIDs(t *testing.T) {
	seen := map[pkg.RelationKind]bool{}
	for _, r := range built(t, Options{}).Relations() {
		var want string
		switch r.Kind {
		case pkg.Calls, pkg.BindsTo:
			want = identity.RelationKey{Source: r.Source, Target: r.Target, Kind: r.Kind, Path: r.Location.Path, Start: r.Location.StartByte, End: r.Location.EndByte}.ID()
		case pkg.LocatedIn:
			want = identity.ContainmentKey{Child: r.Source, Parent: r.Target}.ID()
		default:
			continue
		}
		if r.ID != want {
			t.Fatalf("%s ID %q, want %q", r.Kind, r.ID, want)
		}
		seen[r.Kind] = true
	}
	if !seen[pkg.Calls] || !seen[pkg.BindsTo] || !seen[pkg.LocatedIn] {
		t.Fatalf("missing relation coverage: %v", seen)
	}
}

func compileView(t *testing.T, config pipeline.Config, input extension.Input) ir.View {
	t.Helper()
	g, err := config.Begin(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if err := pipeline.Finish(t.Context(), g, config.Limits, pipeline.SemanticIR); err != nil {
		t.Fatal(err)
	}
	v, err := g.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return v
}
