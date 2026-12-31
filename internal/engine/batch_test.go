package engine

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"sync"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
)

func newTestExtractor(t *testing.T, cache *ExtractionCache) *Extractor {
	t.Helper()
	e, err := NewExtractor(ExtractionOptions{Cache: cache})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func extractTestFacts(t *testing.T, e *Extractor, path, source string) Facts {
	t.Helper()
	f, err := e.Extract(context.Background(), Document{Path: path, Content: []byte(source)})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func buildTestFacts(t *testing.T, snapshot string, opts Options, facts ...Facts) *graph.Graph {
	t.Helper()
	b, err := NewBatch(snapshot, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Add(facts...); err != nil {
		t.Fatal(err)
	}
	g, _, err := b.Analyze(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// +spec=`Facts carry all binding material without an Extractor or Graph cache`
func TestFactsOwnCompleteMaterialAndDetachedViews(t *testing.T) {
	e := newTestExtractor(t, nil)
	caller := extractTestFacts(t, e, "caller.go", "package app\nfunc Caller(){ Target() }\n")
	target := extractTestFacts(t, e, "target.go", "package app\nfunc Target(){}\n")
	caller.Path = "corrupt.go"
	caller.Declarations[0].Name = "corrupt"
	caller.Calls = nil
	before := buildTestFacts(t, "before", Options{}, caller, target)
	calls := before.RelationsFrom(before.Find("caller.go", pkg.Function, "Caller")[0].ID, pkg.Calls)
	if len(calls) != 1 {
		t.Fatalf("opaque artifact lost binding material: %+v", calls)
	}
	after := buildTestFacts(t, "after", Options{}, caller)
	if len(after.RelationsFrom(after.Find("caller.go", pkg.Function, "Caller")[0].ID, pkg.Calls)) != 0 {
		t.Fatal("deleted target leaked across snapshots")
	}
	freshCaller := extractTestFacts(t, newTestExtractor(t, nil), "caller.go", "package app\nfunc Caller(){ Target() }\n")
	fresh := buildTestFacts(t, "after", Options{}, freshCaller)
	if !reflect.DeepEqual(after.Nodes(), fresh.Nodes()) || !reflect.DeepEqual(after.Relations(), fresh.Relations()) || !reflect.DeepEqual(semanticReport(after.Report()), semanticReport(fresh.Report())) {
		t.Fatal("reused facts differ from fresh extraction")
	}
	view, err := caller.View()
	if err != nil || view.Path != "caller.go" || view.Declarations[0].Name != "Caller" {
		t.Fatalf("view aliases caller edits: %+v %v", view, err)
	}
	b, _ := NewBatch("invalid", Options{})
	if err := b.Add(Facts{Path: "fabricated.go"}); err == nil {
		t.Fatal("partial public projection accepted as material")
	}
}

// +spec=`Batch publishes immutable results and never reparses admitted Facts`
func TestBuilderPublicationBudgetsAndLazyQueries(t *testing.T) {
	e := newTestExtractor(t, nil)
	a := extractTestFacts(t, e, "a.go", "package app\nfunc A(){}\n")
	b := extractTestFacts(t, e, "b.go", "package app\nfunc B(){}\n")
	parseObserver = func(string) { t.Error("build reparsed a Facts artifact") }
	defer func() { parseObserver = nil }()
	builder, _ := NewBatch("snapshot", Options{MaxDocuments: 2})
	if err := builder.Add(a); err != nil {
		t.Fatal(err)
	}
	first, _, err := builder.Analyze(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := builder.Add(b); err != nil {
		t.Fatal(err)
	}
	second, _, err := builder.Analyze(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if builder.Result() != second || builder.queue != nil {
		t.Fatal("facts-only build created document scheduling state or an extra publication")
	}
	if len(first.Report().Documents) != 1 || len(second.Report().Documents) != 2 {
		t.Fatal("published result mutated")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := builder.Analyze(canceled); !errors.Is(err, context.Canceled) || builder.Result() != second {
		t.Fatal("canceled build changed publication")
	}
	if _, err := first.Query(canceled, "MATCH (n) RETURN n", nil); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled query poisoned lazy storage")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			rows, err := first.Query(context.Background(), "MATCH (n:Function) RETURN n", nil)
			if err != nil || len(rows) != 1 {
				t.Errorf("concurrent lazy query: %v, %v", rows, err)
			}
		})
	}
	wg.Wait()
	limited, _ := NewBatch("limited", Options{MaxDocuments: 1})
	if err := limited.Add(a, b); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	empty, _, err := limited.Analyze(context.Background())
	if err != nil || len(empty.Nodes()) != 0 {
		t.Fatal("failed admission left partial material")
	}
}

func TestFactsImportEvidenceIsSnapshotOwned(t *testing.T) {
	e := newTestExtractor(t, nil)
	caller := extractTestFacts(t, e, "caller.py", "from dep import run\ndef caller():\n    return run()\n")
	one := extractTestFacts(t, e, "v1.py", "def run():\n    pass\n")
	two := extractTestFacts(t, e, "v2.py", "def run():\n    pass\n")
	contextFor := func(target string) []ImportResolution {
		return []ImportResolution{{Document: "caller.py", Import: caller.Imports[0], Targets: []string{target}, Confidence: pkg.Speculative, Basis: "catalog_candidate"}}
	}
	resolution := contextFor("v1.py")
	builder, err := NewBatch("before", Options{Imports: resolution})
	if err != nil {
		t.Fatal(err)
	}
	resolution[0].Targets[0] = "v2.py"
	if err := builder.Add(caller, one, two); err != nil {
		t.Fatal(err)
	}
	first, _, err := builder.Analyze(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	check := func(g *graph.Graph, path string) {
		t.Helper()
		calls := g.RelationsFrom(g.Find("caller.py", pkg.Function, "caller")[0].ID, pkg.Calls)
		if len(calls) != 1 {
			t.Fatalf("calls: %+v; gaps: %+v", calls, g.Report().Gaps())
		}
		target, _ := g.Node(calls[0].Target)
		if target.Location.Path != path || calls[0].Confidence != pkg.Speculative {
			t.Fatalf("lost context or confidence: %+v %+v", target, calls[0])
		}
	}
	check(first, "v1.py")
	if err := builder.SetInputs(nil, contextFor("v2.py")); err != nil {
		t.Fatal(err)
	}
	second, _, err := builder.Analyze(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	check(second, "v2.py")
	check(first, "v1.py")
}

func TestFactsNestedGoModuleContext(t *testing.T) {
	e := newTestExtractor(t, nil)
	caller := extractTestFacts(t, e, "cmd/main.go", "package main\nimport \"example/lib\"\nfunc main(){ lib.Work() }\n")
	target := extractTestFacts(t, e, "modules/lib/work.go", "package lib\nfunc Work(){}\n")
	opts := Options{Components: []pkg.Component{{Root: ".", GoModule: "example/app"}, {Root: "modules/lib", GoModule: "example/lib"}}}
	g := buildTestFacts(t, "go", opts, caller, target)
	calls := g.RelationsFrom(g.Find("cmd/main.go", pkg.Function, "main")[0].ID, pkg.Calls)
	if len(calls) != 1 {
		t.Fatalf("nested module call not bound: %+v", g.Report())
	}
	opts.Components[1].GoModule = "example/renamed"
	after := buildTestFacts(t, "renamed-module", opts, caller, target)
	if len(after.RelationsFrom(after.Find("cmd/main.go", pkg.Function, "main")[0].ID, pkg.Calls)) != 0 {
		t.Fatal("module configuration reused old binding")
	}
}

func TestBuildConcurrencyOptions(t *testing.T) {
	if _, err := NewBatch("rev", Options{Resources: ResourcePolicy{Concurrency: -1}}); err == nil {
		t.Fatal("negative concurrency accepted")
	}
	g, err := NewBatch("rev", Options{})
	if err != nil || g.opts.Resources.Concurrency != min(runtime.GOMAXPROCS(0), 4) {
		t.Fatalf("automatic concurrency: %v, %v", g, err)
	}
}

// +case=Invalid components fail atomically. Component evidence shares one budget.
// +link=component://docs/analysis.md
func TestComponentInputs(t *testing.T) {
	c := pkg.Component{Root: "app", Manifests: []string{"app/package.json"}}
	b, err := NewBatch("snapshot", Options{Components: []pkg.Component{c}, Resources: ResourcePolicy{MaxEvidence: 3}})
	if err != nil {
		t.Fatal(err)
	}
	c.Manifests[0] = "elsewhere/package.json"
	for _, bad := range [][]pkg.Component{
		{c}, {{Root: "."}, {Root: "."}}, {{Root: "../app"}}, {{Root: ""}},
	} {
		if err := b.SetInputs(bad, nil); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	d := &pkg.TypeScriptDeclarations{Globals: map[string]pkg.DeclarationBinding{"item": {Value: "?"}}}
	if err := b.SetInputs([]pkg.Component{{Root: "a", TypeScriptDeclarations: d}, {Root: "b", TypeScriptDeclarations: d}}, nil); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	if got := b.resolution.Owner("app/index.ts").Manifests; len(got) != 1 || got[0] != "app/package.json" {
		t.Fatal(got)
	}
	if got := b.resolution.Owner("application/index.ts"); got.Root != "" {
		t.Fatal(got)
	}
}

// +case=Repeated external facts admit a single document. Projecting a
// file-only document consumes one entity plus its root directory and leaves the extractor intact.
// +link=component://docs/engine.md#按批次执行分析
func TestDocumentAdmissionBudget(t *testing.T) {
	b, err := NewBatch("snapshot", Options{Admission: &AdmissionPolicy{ParseTags: []Tag{}}, Resources: ResourcePolicy{Analysis: AnalysisLimits{Entities: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	extractor := newTestExtractor(t, nil)
	f := extractTestFacts(t, extractor, "main.ts", "export function run(){}")
	if err := b.Add(f, f); err != nil {
		t.Fatal(err)
	}
	if len(b.sources.Index.Nodes) != 2 || len(b.sources.Scope.Names) != 1 || len(b.sources.Index.Files["main.ts"].Declarations) != 0 || len(f.raw.Declarations) == 0 {
		t.Fatal("admission duplicated the document or changed the extracted facts")
	}
	published, report, err := b.Analyze(t.Context())
	if err != nil || report.Analysis.Entities != 2 {
		t.Fatalf("entities=%d err=%v", report.Analysis.Entities, err)
	}
	if err := b.Add(extractTestFacts(t, extractor, "other.ts", "export const other=1")); err != nil {
		t.Fatal(err)
	}
	_, _, err = b.Analyze(t.Context())
	var budget *BuildBudgetError
	if !errors.As(err, &budget) || budget.Resource != "Entities" || b.Result() != published {
		t.Fatalf("second document escaped entity limit or replaced the publication: %v", err)
	}
}
