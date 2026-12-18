package codegraph

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/compiler"
	"github.com/compforge/codegraph/internal/language"
	"github.com/compforge/codegraph/internal/semantic"
)

// +case:id=publication_budget,desc=`Many source uses fit a small selected graph without allocating Reference nodes`
func TestPublicationBudgetExcludesUnselectedUses(t *testing.T) {
	ctx := context.Background()
	doc := Document{Path: "app.ts", Content: []byte("function run() {}\nfunction handle() {\n" + strings.Repeat("run();\n", 100) + "}\n")}
	full, _, err := Build(ctx, "full", []Document{doc}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	policy := AnalysisAdmission()
	graph, report, err := Build(ctx, "analysis", []Document{doc}, Options{Admission: policy, MaxNodes: 5})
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
	if _, _, err := Build(ctx, "full", []Document{doc}, Options{MaxNodes: 5}); !errors.Is(err, ErrBuildBudget) {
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
			b, err := NewBuilder("budget", Options{Admission: AnalysisAdmission(), Analysis: tc.limits})
			if err != nil {
				t.Fatal(err)
			}
			old := b.Result()
			_, err = b.addDocumentsSync(context.Background(), doc)
			var budget *BuildBudgetError
			if !errors.As(err, &budget) || !errors.Is(err, ErrBuildBudget) || budget.Stage != tc.stage || budget.Resource != tc.name {
				t.Fatalf("wrong failure: %v", err)
			}
			if b.Result() != old {
				t.Fatal("failed stage replaced the previous graph")
			}
		})
	}
}

func TestSelectorAndAssemblerLeaveSemanticFactsUnchanged(t *testing.T) {
	ctx := context.Background()
	extractor := newTestExtractor(t, nil)
	facts := extractTestFacts(t, extractor, "app.ts", "function run(){}\nfunction handle(){const local=run();return local;}")
	scope := semantic.NewBuildScope(map[string]semantic.Facts{"app.ts": *facts.raw}, "")
	config := compiler.Config{Limits: semantic.Limits{Entities: 1000, Relations: 1000, Evidence: 1000}, Lookup: language.Lookup}
	model, err := config.Compile(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	index := model.Index
	entities := make(map[semantic.Ref]semantic.Entity)
	for k, v := range index.Entities {
		entities[k] = v
	}
	edges := append([]semantic.Edge(nil), index.Edges...)
	bindings := append([]semantic.Binding(nil), facts.raw.Lexical.Bindings...)
	opts := Options{Admission: AnalysisAdmission()}
	if err := defaults(&opts); err != nil {
		t.Fatal(err)
	}
	tags, err := NewTagMatcher(nil)
	if err != nil {
		t.Fatal(err)
	}
	var previous SelectionReport
	for i := 0; i < 10; i++ {
		selector := entitySelector{index: index, policy: opts.Admission, limit: opts.Analysis.SelectionSteps}
		if _, err := selector.Select(ctx); err != nil {
			t.Fatal(err)
		}
		assembler := newGraphAssembler(&selector, opts, tags)
		if err := assembler.Assemble(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(index.Entities, entities) || !reflect.DeepEqual(index.Edges, edges) || !reflect.DeepEqual(facts.raw.Lexical.Bindings, bindings) {
			t.Fatal("publication mutated semantics")
		}
		current := SelectionReport{Steps: selector.steps}
		if i > 0 && current != previous {
			t.Fatal("selection work depends on map traversal order")
		}
		previous = current
	}
}

func TestSymbolOnlyPolicyPreservesFailureContextByPolicy(t *testing.T) {
	for _, kind := range []NodeKind{DocumentNodeKind, DirectoryNodeKind, Function} {
		b, err := NewBuilder("failure", Options{Admission: &AdmissionPolicy{NodeKinds: []NodeKind{kind}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.AddFailure(Document{Path: "sub/bad.ts", Content: []byte("bad")}, errors.New("fixture failure")); err != nil {
			t.Fatal(err)
		}
		g, r, err := b.Build(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Diagnostics) != 1 {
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
		b, err := NewBuilder("excluded", Options{Admission: AnalysisAdmission(), MaxDocuments: 1, MaxSourceBytes: int64(len(docs[1].Content))})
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
			if _, _, err := b.Build(ctx); err != nil {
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
		if want := (MaterialReport{Submitted: 2, Accepted: 1, Excluded: 1}); b.Report().Materials != want {
			t.Fatalf("material outcomes = %+v, want %+v", b.Report().Materials, want)
		}
	}
}

// +case:id=material_outcomes,desc=`Scope exclusions and parse failures reconcile with submitted materials`
func TestMaterialOutcomesReconcile(t *testing.T) {
	ctx := context.Background()
	_, report, err := Build(ctx, "scope", []Document{
		{Path: "src/main.go", Content: []byte("package p\nfunc F(){}\n")},
		{Path: "outside.go", Content: []byte("package p\n")},
	}, Options{Scope: []string{"src"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := (MaterialReport{Submitted: 2, Accepted: 1, Excluded: 1}); report.Materials != want {
		t.Fatalf("scope outcomes = %+v, want %+v", report.Materials, want)
	}
	if !hasDiagnostic(report, "out_of_scope") {
		t.Fatal("scope diagnostic lost")
	}
	b, err := NewBuilder("failed", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.AddFailure(Document{Path: "bad.go"}, errors.New("parser failed")); err != nil {
		t.Fatal(err)
	}
	_, report, err = b.Build(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := (MaterialReport{Submitted: 1, Failed: 1}); report.Materials != want {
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
		b, err := NewBuilder("identity", Options{Admission: &AdmissionPolicy{ExcludedTags: []Tag{SourceTag}}})
		if err != nil {
			t.Fatal(err)
		}
		if !batch {
			if err := b.Add(link); err != nil {
				t.Fatal(err)
			}
			if _, _, err := b.Build(ctx); err != nil {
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
		_, report, err := b.Build(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := MaterialReport{Submitted: 1, Accepted: 1}
		if batch {
			want = MaterialReport{}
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
	b, err := NewBuilder("outcome", Options{Admission: &AdmissionPolicy{ExcludedTags: []Tag{SourceTag}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Add(source, link); err != nil {
		t.Fatal(err)
	}
	_, report, err := b.Build(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Materials != (MaterialReport{Submitted: 1, Accepted: 1}) || hasDiagnostic(report, "excluded_material") {
		t.Fatalf("stale excluded outcome: %+v", report)
	}
}

// +case:id=resolver_budget,desc=`Resolver exhaustion retains typed budget classification and the previous graph`
func TestResolverBudgetPreservesClassification(t *testing.T) {
	ctx := context.Background()
	extractor := newTestExtractor(t, nil)
	facts := extractTestFacts(t, extractor, "main.go", "package p\nfunc F(){}\nfunc G(){F();F();F();F();F();}\n")
	b, err := NewBuilder("budget", Options{Analysis: AnalysisLimits{Evidence: 8}})
	if err != nil {
		t.Fatal(err)
	}
	previous := b.Result()
	if err := b.Add(facts); err != nil {
		t.Fatal(err)
	}
	_, _, err = b.Build(ctx)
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
	build := func(withLib bool) *semantic.Graph {
		t.Helper()
		files := map[string]semantic.Facts{"use.ts": *src.raw}
		if withLib {
			files["lib.ts"] = *lib.raw
		}
		scope, _ := language.Prepare(semantic.NewBuildScope(files, ""), semantic.AnalysisPlan{})
		config := compiler.Config{Limits: semantic.Limits{Entities: 1000, Relations: 1000, Evidence: 1000}, Lookup: language.Lookup}
		model, err := config.Compile(t.Context(), scope)
		if err != nil {
			t.Fatal(err)
		}
		return model
	}
	find := func(m *semantic.Graph) semantic.ReferenceBinding {
		t.Helper()
		for _, b := range m.Bindings {
			if b.Path == "use.ts" && src.raw.References[b.Reference].Name == "second" {
				return b
			}
		}
		t.Fatal("missing member occurrence")
		return semantic.ReferenceBinding{}
	}
	old := build(false)
	current := build(true)
	before, after := find(old), find(current)
	if before.Reference != after.Reference || before.State != semantic.Unresolved || before.Reason != "receiver_type_unknown" || len(before.Targets) != 0 {
		t.Fatalf("old %+v", before)
	}
	if len(after.Targets) != 1 || after.Basis != "typed_member" || after.Reason != "" || after.State != semantic.Candidates && after.State != semantic.Bound {
		t.Fatalf("new %+v", after)
	}
	target := after.Targets[0]
	if target.Path != "lib.ts" || lib.raw.Declarations[target.Declaration].Name != "second" {
		t.Fatal(target)
	}
	var symbols []semantic.Symbol
	for i, d := range lib.raw.Declarations {
		if d.Name == "Item" {
			symbols = append(symbols, current.Index.SymbolOf(semantic.DeclarationRef("lib.ts", i)))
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
			_, report, err := Build(t.Context(), "types", docs, Options{})
			if err != nil {
				t.Fatal(err)
			}
			steps := report.Analysis.TypeSteps
			if steps < 2 {
				t.Fatalf("no inferred candidate: %d steps", steps)
			}
			_, _, err = Build(t.Context(), "types", docs, Options{Analysis: AnalysisLimits{TypeSteps: steps - 1}})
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
	_, report, err := Build(t.Context(), "flow", docs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	steps := report.Analysis.FlowSteps
	if steps < 2 {
		t.Fatalf("missing flow work: %d", steps)
	}
	graph, _, err := Build(t.Context(), "flow", docs, Options{Analysis: AnalysisLimits{FlowSteps: steps - 1}})
	var budget *BuildBudgetError
	if graph != nil || !errors.As(err, &budget) || budget.Resource != "FlowSteps" {
		t.Fatalf("expected flow budget exhaustion without publication, got %v, %v", graph, err)
	}
}
