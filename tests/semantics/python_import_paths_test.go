package semantics_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case:id=python-package-layout,expect=`Absolute imports use bounded layout candidates and never claim runtime search-path certainty`
func TestPythonAbsoluteImportsBelowSnapshotRoot(t *testing.T) {
	for _, prefix := range []string{"", "src/", "sdks/python/source/"} {
		t.Run(prefix, func(t *testing.T) {
			g, _, err := codegraph.Analyze(context.Background(), "layout", []codegraph.Document{
				{Path: prefix + "pkg/app.py", Content: []byte("from pkg.lib import work as run\nimport pkg.lib as api\ndef entry():\n    run()\n    api.work()\ndef shadow(run):\n    run()\n")},
				{Path: prefix + "pkg/lib.py", Content: []byte("def work(): pass\n")},
			}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (:Function {name:'entry'})-[r:calls]->(target:Function {name:'work'}) RETURN r,target`, nil)
			if len(rows) != 2 {
				t.Fatalf("calls=%v diagnostics=%v", rows, g.Report().Gaps())
			}
			for _, row := range rows {
				if row["r"].(codegraph.Relation).Confidence != codegraph.Constrained || row["target"].(codegraph.Node).Location.Path != prefix+"pkg/lib.py" {
					t.Fatal(row)
				}
			}
			if rows := query(t, g, `MATCH (:Function {name:'shadow'})-[:calls]->(:Function {name:'work'}) RETURN 1`, nil); len(rows) != 0 {
				t.Fatal(rows)
			}
			refs := query(t, g, `MATCH (:Function {name:'entry'})-[r:reads]->(:Function {name:'work'}) RETURN r`, nil)
			if len(refs) != 0 {
				t.Fatal(refs)
			}
			for _, row := range refs {
				if row["r"].(codegraph.Relation).Confidence != codegraph.Constrained {
					t.Fatal(row)
				}
			}
		})
	}
}

func TestPythonPackageLayoutReExportAndReload(t *testing.T) {
	ctx := context.Background()
	g, report, err := buildTestBuilder(ctx, "reload", []codegraph.Document{{Path: "sdk/pkg/app.py", Content: []byte("from pkg import run\ndef entry(): return run()\n")}}, codegraph.Options{})
	if err != nil || !hasDiagnostic(report, "unresolved_import") {
		t.Fatal(report, err)
	}
	if err := g.AddDocuments(ctx,
		codegraph.Document{Path: "sdk/pkg/__init__.py", Content: []byte("from .lib import work as run\n")},
		codegraph.Document{Path: "sdk/pkg/lib.py", Content: []byte("def work(): pass\n")},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	rows := query(t, g.Result(), `MATCH (:Function {name:'entry'})-[r:calls]->(target:Function {name:'work'}) RETURN r,target`, nil)
	if len(rows) != 1 || rows[0]["r"].(codegraph.Relation).Confidence != codegraph.Constrained || rows[0]["target"].(codegraph.Node).Location.Path != "sdk/pkg/lib.py" {
		t.Fatal(rows)
	}
}

func TestPythonPackageLayoutAmbiguityAndBoundaries(t *testing.T) {
	g, _, err := codegraph.Analyze(context.Background(), "ambiguous", []codegraph.Document{
		{Path: "src/pkg/app.py", Content: []byte("from pkg.lib import work\nfrom external.lib import missing\ndef entry():\n    work()\n    missing()\n")},
		{Path: "pkg/lib.py", Content: []byte("def work(): pass\n")},
		{Path: "src/pkg/lib.py", Content: []byte("def work(): pass\n")},
		{Path: "elsewhere/pkg/lib.py", Content: []byte("def work(): pass\n")},
		{Path: "src/external/lib.py", Content: []byte("def missing(): pass\n")},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'entry'})-[r:calls]->(target:Function {name:'work'}) RETURN r,target`, nil)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		if row["r"].(codegraph.Relation).Confidence != codegraph.Constrained || strings.HasPrefix(row["target"].(codegraph.Node).Location.Path, "elsewhere/") {
			t.Fatal(row)
		}
	}
	if rows := query(t, g, `MATCH (:Function {name:'entry'})-[:calls]->(:Function {name:'missing'}) RETURN 1`, nil); len(rows) != 0 {
		t.Fatal("unrelated source roots must not be guessed", rows)
	}
}

func TestPythonPackageLayoutStubsAndRelativeImports(t *testing.T) {
	for _, ext := range []string{".py", ".pyi"} {
		t.Run(ext, func(t *testing.T) {
			g, _, err := codegraph.Analyze(context.Background(), "forms", []codegraph.Document{
				{Path: "sdk/pkg/app.py", Content: []byte("from .lib import work as relative\nfrom pkg.lib import work as absolute\ndef entry():\n    relative()\n    absolute()\n")},
				{Path: "sdk/pkg/lib" + ext, Content: []byte("def work(): ...\n")},
			}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (:Function {name:'entry'})-[r:calls]->(:Function {name:'work'}) RETURN r`, nil)
			if len(rows) != 2 {
				t.Fatal(rows)
			}
			counts := map[codegraph.Confidence]int{}
			for _, row := range rows {
				counts[row["r"].(codegraph.Relation).Confidence]++
			}
			if counts[codegraph.Exact] != 1 || counts[codegraph.Constrained] != 1 {
				t.Fatal(counts)
			}
		})
	}
}

func TestPythonPackageLayoutBudgetIsAtomic(t *testing.T) {
	ctx := context.Background()
	g, err := codegraph.NewBatch("budget", codegraph.Options{Resources: codegraph.ResourcePolicy{MaxRelations: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := g.AddDocuments(ctx,
		codegraph.Document{Path: "src/pkg/app.py", Content: []byte("from pkg.lib import work\ndef entry(): return work()\n")},
		codegraph.Document{Path: "src/pkg/lib.py", Content: []byte("def work(): pass\n")},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Wait(ctx); !errors.Is(err, codegraph.ErrBuildBudget) || len(g.Result().Nodes()) != 0 || len(g.Result().Relations()) != 0 {
		t.Fatal(err, g.Result().Nodes(), g.Result().Relations())
	}
}

// +case:id=python-sibling-binding,expect=`Standalone modules bind explicit imports to sibling declarations and preserve lexical shadowing`
func TestPythonSiblingBindings(t *testing.T) {
	const app = "tools/client.py"
	g, _, err := codegraph.Analyze(t.Context(), "siblings", []codegraph.Document{
		{Path: app, Content: []byte("from jobs import work as run\nimport jobs as api\ndef entry():\n    run()\n    api.work()\ndef shadow(run): return run()\n")},
		{Path: "tools/jobs.py", Content: []byte("def work(): pass\n")},
		{Path: "other/jobs.py", Content: []byte("def work(): pass\n")},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	calls := query(t, g, `MATCH (f:Function)-[r:calls]->(target:Function {name:'work'}) RETURN f, r, target`, nil)
	if len(calls) != 2 {
		t.Fatalf("calls=%v diagnostics=%v", calls, g.Report().Gaps())
	}
	for _, row := range calls {
		if row["f"].(codegraph.Node).Name != "entry" || row["target"].(codegraph.Node).Location.Path != "tools/jobs.py" || row["r"].(codegraph.Relation).Confidence != codegraph.Constrained {
			t.Fatal(row)
		}
	}
	uses := query(t, g, `MATCH (:Function {name:'entry'})<-[:occurs_in]-(site)-[r:binds_to]->(:Function {name:'work'}) RETURN r`, nil)
	aliases := query(t, g, `MATCH (:Function {name:'entry'})<-[:occurs_in]-(site)-[:binds_to]->(:Import)-[r:aliases]->(:Function {name:'work'}) RETURN r`, nil)
	if len(uses) != 1 || len(aliases) != 1 || aliases[0]["r"].(codegraph.Relation).Confidence != codegraph.Constrained {
		t.Fatalf("direct=%v via import=%v", uses, aliases)
	}
}

// +case:id=python-sibling-boundaries,expect=`Package boundaries, competing providers and caller decisions limit standalone sibling lookup`
func TestPythonSiblingBoundaries(t *testing.T) {
	const source = "from jobs import work\ndef entry(): return work()\n"
	for _, tc := range []struct{ name, extra, want string }{
		{"package", "tools/__init__.py", ""},
		{"stub package", "tools/__init__.pyi", ""},
		{"competing stub", "tools/jobs.pyi", ""},
		{"competing package", "tools/jobs/__init__.py", ""},
		{"root module", "jobs.py", "jobs.py"},
		{"gitlink", "jobs", ""},
		{"explicit empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docs := []codegraph.Document{{Path: "tools/client.py", Content: []byte(source)}, {Path: "tools/jobs.py", Content: []byte("def work(): pass\n")}}
			var opts codegraph.Options
			if tc.extra == "jobs" {
				docs = append(docs, codegraph.Document{Path: tc.extra, Gitlink: "0123456789012345678901234567890123456789"})
			} else if tc.extra != "" {
				docs = append(docs, codegraph.Document{Path: tc.extra, Content: []byte("def work(): pass\n")})
			} else {
				e, err := codegraph.NewExtractor(codegraph.ExtractionOptions{})
				if err != nil {
					t.Fatal(err)
				}
				facts, err := e.Extract(t.Context(), docs[0])
				if err != nil {
					t.Fatal(err)
				}
				opts.Imports = []codegraph.ImportResolution{{Document: facts.Path, Import: facts.Imports[0], Confidence: codegraph.Exact}}
			}
			g, _, err := codegraph.Analyze(t.Context(), "boundary", docs, opts)
			if err != nil {
				t.Fatal(err)
			}
			calls := query(t, g, `MATCH (:Function {name:'entry'})-[:calls]->(target:Function) RETURN target`, nil)
			if tc.want == "" {
				if len(calls) != 0 {
					t.Fatal(calls)
				}
			} else if len(calls) != 1 || calls[0]["target"].(codegraph.Node).Location.Path != tc.want {
				t.Fatal(calls)
			}
		})
	}
}

func TestPythonSiblingRebindAfterPackageAdmission(t *testing.T) {
	ctx := t.Context()
	b, _, err := buildTestBuilder(ctx, "batch", []codegraph.Document{
		{Path: "tools/client.py", Content: []byte("from jobs import work\ndef entry(): return work()\n")},
		{Path: "tools/jobs.py", Content: []byte("def work(): pass\n")},
	}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	before := b.Result()
	if err := b.AddDocuments(ctx, codegraph.Document{Path: "tools/__init__.py", Content: []byte("# package\n")}); err != nil {
		t.Fatal(err)
	}
	report, err := b.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const calls = `MATCH (:Function {name:'entry'})-[:calls]->(:Function {name:'work'}) RETURN 1`
	if len(query(t, before, calls, nil)) != 1 || len(query(t, b.Result(), calls, nil)) != 0 || !hasDiagnostic(report, "unresolved_import") {
		t.Fatalf("package boundary did not revise the binding: %v", report.Gaps())
	}
}

// +case=An admitted descendant keeps missing imports under its Python root
// visible. A different project, a path prefix or another language cannot.
// +link=component://docs/frontend/python.md#模块与导入
func TestPythonProjectRootsAcrossBatches(t *testing.T) {
	ctx := t.Context()
	b, report, err := buildTestBuilder(ctx, "roots", []codegraph.Document{
		{Path: "workspace/pyproject.toml", Content: []byte("[project]\nname='outer'\n")},
		{Path: "workspace/src/jobs/tasks.py", Content: []byte("def run(): pass\n")},
		{Path: "workspace/app/pyproject.toml", Content: []byte("[project]\nname='app'\n")},
		{Path: "workspace/app/main.py", Content: []byte("from jobs.tasks import run\ndef entry(): return run()\n")},
		{Path: "workspace/app/src/jobs_extra/tasks.py", Content: []byte("def run(): pass\n")},
		{Path: "workspace/app/src/jobs/tasks.ts", Content: []byte("export function run() {}")},
	}, codegraph.Options{})
	if err != nil || len(report.Gaps()) != 0 || report.Analysis.Uses != 0 {
		t.Fatalf("expected an external import: %v %v", report, err)
	}
	add := func(name string) analysis.GraphReport {
		t.Helper()
		r, err := addDocumentsSync(b, ctx, codegraph.Document{Path: name, Content: []byte("def run() -> None: ...\n")})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := add("workspace/app/src/jobs/other/api.pyi"); !hasDiagnostic(r, "unresolved_import") {
		t.Fatalf("missing child hidden: %v", r)
	}
	before := b.Result()
	const target = "workspace/app/src/jobs/tasks.pyi"
	r := add(target)
	const calls = `MATCH (:Function {name:'entry'})-[:calls]->(target:Function {name:'run'}) RETURN target`
	rows := query(t, b.Result(), calls, nil)
	if len(r.Gaps()) != 0 || len(rows) != 1 || rows[0]["target"].(codegraph.Node).Location.Path != target || len(query(t, before, calls, nil)) != 0 {
		t.Fatalf("calls=%v gaps=%v", rows, r.Gaps())
	}
}

// +case=An imported child may be a stub, a stub package or a gitlink.
// +link=component://docs/frontend/python.md#模块与导入
func TestPythonProjectChildModules(t *testing.T) {
	const app = "app/main.py"
	for _, child := range []codegraph.Document{
		{Path: "app/src/jobs/tasks.pyi", Content: []byte("def run(): ...\n")},
		{Path: "app/src/jobs/tasks/__init__.pyi", Content: []byte("def run(): ...\n")},
		{Path: "app/src/jobs/tasks", Gitlink: "0123456789012345678901234567890123456789"},
	} {
		t.Run(child.Path, func(t *testing.T) {
			g, report, err := codegraph.Analyze(t.Context(), "children", []codegraph.Document{
				{Path: "app/pyproject.toml", Content: []byte("[project]\nname='app'\n")},
				{Path: app, Content: []byte("from jobs import tasks\n")},
				child,
			}, codegraph.Options{})
			if err != nil {
				t.Fatal(err)
			}
			imports := g.RelationsFrom(codegraph.DocumentID(app), codegraph.Imports)
			if len(imports) != 1 || hasDiagnostic(report, "unresolved_import") {
				t.Fatalf("imports=%v gaps=%v", imports, report.Gaps())
			}
			checkDependencyEvidence(t, g, imports[0].ID)
			if deps := g.DocumentDependencies(); len(deps) != 1 || deps[0].Target != codegraph.DocumentID(child.Path) {
				t.Fatal(deps)
			}
		})
	}
}
