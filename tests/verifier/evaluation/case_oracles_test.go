package evaluation_test

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/tests/cases"
	"github.com/compforge/codegraph/tests/verifier/oracle"
	"golang.org/x/mod/modfile"

	"github.com/compforge/codegraph/pkg/analysis"
)

const caseRoot = "../../cases/testdata"

var caseLanguage = flag.String("language", "", "select one language directory")
var caseSelector = flag.String("case", "", "select a case or directory under testdata")
var caseReportDir = flag.String("case-report-dir", "", "optional evidence for compiler checks on language cases")

// +case=`Namespace ownership and binding are verified together against independent source answers; submission schedules preserve the entire published graph`
func TestCaseOracles(t *testing.T) {
	rootFS := os.DirFS(caseRoot)
	selected, err := cases.Select(rootFS, *caseLanguage, *caseSelector)
	if err != nil {
		t.Fatal(err)
	}
	selected = slices.DeleteFunc(selected, func(c cases.Case) bool { return c.Oracle == nil })
	if len(selected) == 0 {
		t.Fatalf("no cases with [oracle] for language=%q case=%q", *caseLanguage, *caseSelector)
	}
	results := make([]fixtureResult, len(selected))
	for i, c := range selected {
		language, _, _ := strings.Cut(c.ID, "/")
		results[i] = fixtureResult{ID: c.ID, Language: language, Status: "not_run"}
	}
	writeFixtureSummary(t, *caseReportDir, results, "running")
	t.Cleanup(func() {
		status := "measured"
		if t.Failed() {
			status = "failed"
		}
		writeFixtureSummary(t, *caseReportDir, results, status)
	})
	for i, spec := range selected {
		t.Run(spec.ID, func(t *testing.T) {
			result := &results[i]
			result.Status = "error"
			root, inputs, opts := prepareCase(t, spec, result.Language)
			ctx := t.Context()
			o, docs, _, err := inputs.load(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			if len(docs) == 0 {
				t.Fatal("oracle selected no source documents")
			}
			if len(o.Diagnostics) != 0 {
				t.Fatalf("fixture compiler diagnostics: %+v", o.Diagnostics)
			}
			b, err := cg.NewBatch(spec.ID, opts)
			if err != nil {
				t.Fatal(err)
			}
			a, err := observeSources(ctx, b, docs)
			if err != nil {
				t.Fatal(err)
			}
			e := result.measure(o, a, len(docs))
			result.Contracts = "running"
			t.Cleanup(func() {
				result.Contracts = "passed"
				if t.Failed() {
					result.Contracts = "failed"
				}
				if *caseReportDir != "" {
					dir := filepath.Join(*caseReportDir, spec.ID)
					if err := os.MkdirAll(dir, 0755); err != nil {
						t.Fatal(err)
					}
					writeJSON(t, filepath.Join(dir, "oracle.json"), o)
					writeJSON(t, filepath.Join(dir, "graph.json"), a)
					writeJSON(t, filepath.Join(dir, "result.json"), result)
				}
			})
			// Every missing static call must match an explicitly reviewed source gap.
			// Gaps stay in the denominator and never permit alternate targets.
			calls := e.Bindings[cg.Calls]
			if calls.Expected != *spec.Oracle.Calls || calls.otherTargets() != 0 || e.Verdict == "failed" {
				t.Errorf("binding: %+v; findings=%+v", calls, e.Findings)
			}
			for name, m := range e.Measurements {
				if strings.HasPrefix(name, "organizations/") || strings.HasPrefix(name, "organization_structure/") || strings.HasPrefix(name, "declarations/contract/") {
					if m.Expected != m.Found || m.Unexpected != 0 {
						t.Errorf("%s: %+v", name, m)
					}
				}
			}
			if expected := spec.Oracle.References; expected != nil {
				refs := e.Bindings[oracle.References]
				if refs.Expected != *expected || refs.Hit != *expected || refs.otherTargets() != 0 {
					t.Errorf("reference targets: %+v", refs)
				}
			}
			if expected := spec.Oracle.PropertyTargets; expected != nil {
				m := e.Measurements["property_targets/all"]
				if m == nil || m.Expected != *expected || m.Found != *expected || m.Unexpected != 0 {
					t.Errorf("compiler property targets: %+v", m)
				}
			}
			if expected := spec.Oracle.SymbolPairs; expected != nil {
				m := e.metric("symbol_pairs/cross_document/constrained")
				if m.Expected != *expected || m.Found != *expected {
					t.Errorf("cross-document symbol pairs: got %d/%d, want %d/%d", m.Found, m.Expected, *expected, *expected)
				}
			}
			assertKnownCallGaps(t, root, inputs.ConfigDir, o, e)
			if spec.Oracle.CheckShadowing {
				assertWrongPackageRejected(t, o, a)
			}
			assertSubmissionSchedules(t, docs, opts, a)
			t.Logf("%s: %s; 6 submission schedules; reviewed fixtures, separate from repository scorecard", spec.ID, summary(e))
		})
	}
}

func prepareCase(t *testing.T, spec cases.Case, language string) (string, oracleInputs, cg.Options) {
	t.Helper()
	sources, err := spec.LoadDocuments(os.DirFS(caseRoot))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	inputs := oracleInputs{Language: language, ConfigDir: filepath.Join(caseRoot, spec.ID, "oracle"), SourceRoot: "."}
	opts := cg.Options{}
	for _, doc := range sources {
		dest := filepath.Join(root, doc.Path)
		if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, doc.Content, 0644); err != nil {
			t.Fatal(err)
		}
		if inputs.Language == "go" && path.Base(doc.Path) == "go.mod" {
			module := modfile.ModulePath(doc.Content)
			if module == "" {
				t.Fatalf("%s: missing module path", doc.Path)
			}
			dir := path.Dir(doc.Path)
			inputs.ModuleRoots = append(inputs.ModuleRoots, dir)
			opts.Components = append(opts.Components, cg.Component{Root: dir, GoModule: module})
		}
	}
	if inputs.Language == "go" && len(inputs.ModuleRoots) == 0 {
		t.Fatal("Go oracle requires go.mod")
	}

	return root, inputs, opts
}

func assertSubmissionSchedules(t *testing.T, docs []cg.Document, opts cg.Options, want observed) {
	t.Helper()
	for _, concurrency := range []int{1, 4} {
		for _, schedule := range []string{"batch-reversed", "one-by-one", "caller-first"} {
			t.Run(fmt.Sprintf("%s/workers-%d", schedule, concurrency), func(t *testing.T) {
				ordered := slices.Clone(docs)
				switch schedule {
				case "batch-reversed":
					slices.Reverse(ordered)
				case "caller-first":
					// The fixture's main file refers to definitions supplied only later.
					slices.SortStableFunc(ordered, func(a, b cg.Document) int {
						main := func(d cg.Document) int {
							if strings.Contains(d.Path, "main.") {
								return 0
							}
							return 1
						}
						return main(a) - main(b)
					})
				}
				opts.Resources.Concurrency = concurrency
				b, err := cg.NewBatch(want.Report.Snapshot, opts)
				if err != nil {
					t.Fatal(err)
				}
				type publication struct {
					graph     *cg.Graph
					nodes     []cg.Node
					relations []cg.Relation
					report    analysis.GraphReport
				}
				var history []publication
				for i := 0; i < len(ordered); {
					end := i + 1
					if schedule == "batch-reversed" {
						end = len(ordered)
					}
					if err := b.AddDocuments(context.Background(), ordered[i:end]...); err != nil {
						t.Fatal(err)
					}
					if _, err := b.Wait(context.Background()); err != nil {
						t.Fatal(err)
					}
					g := b.Result()
					history = append(history, publication{g, g.Nodes(), g.Relations(), g.Report()})
					i = end
				}
				// A repeated input cannot duplicate an occurrence or upgrade its evidence.
				if err := b.AddDocuments(context.Background(), ordered...); err != nil {
					t.Fatal(err)
				}
				if _, err := b.Wait(context.Background()); err != nil {
					t.Fatal(err)
				}
				for _, old := range history {
					if !reflect.DeepEqual(old.nodes, old.graph.Nodes()) || !reflect.DeepEqual(old.relations, old.graph.Relations()) || !reflect.DeepEqual(old.report, old.graph.Report()) {
						t.Fatal("supplement mutated a prior publication")
					}
				}
				got := b.Result()
				if !reflect.DeepEqual(want.Nodes, got.Nodes()) {
					t.Error("submission schedule changed nodes")
				}
				if !reflect.DeepEqual(want.Relations, got.Relations()) {
					t.Error("submission schedule changed relations or evidence")
				}
				if !reflect.DeepEqual(semanticBuildReport(want.Report), semanticBuildReport(got.Report())) {
					t.Errorf("submission schedule changed diagnostics/report: got %+v; want %+v", got.Report(), want.Report)
				}
			})
		}
	}
}

// A same-named declaration in another namespace must not pass the target scorer,
// even when every organization edge is otherwise correct.
func assertWrongPackageRejected(t *testing.T, o *oracle.Snapshot, a observed) {
	t.Helper()
	for i, r := range a.Relations {
		if r.Kind != cg.Calls {
			continue
		}
		var target cg.Node
		for _, n := range a.Nodes {
			if n.ID == r.Target {
				target = n
				break
			}
		}
		if target.Location == nil {
			continue
		}
		for _, wrong := range a.Nodes {
			if wrong.Name != target.Name || wrong.Kind != target.Kind || wrong.Location == nil || wrong.Location.Path == target.Location.Path {
				continue
			}
			original := evaluate(o, a)
			mutated := a
			mutated.Relations = slices.Clone(a.Relations)
			mutated.Relations[i].Target = wrong.ID
			mutated.Relations[i].Confidence = cg.Exact
			bad := evaluate(o, mutated)
			if bad.Verdict != "failed" || bad.Bindings[cg.Calls].otherTargets() <= original.Bindings[cg.Calls].otherTargets() {
				t.Fatal("same-name wrong namespace escaped scoring")
			}
			return
		}
	}
	t.Fatal("fixture did not exercise a same-name cross-namespace call")
}

// Known limitations are matched by source occurrence, never by an allowed count.
// An unrelated regression cannot replace a documented gap and keep this green.
func assertKnownCallGaps(t *testing.T, root, configDir string, o *oracle.Snapshot, e evaluation) {
	t.Helper()
	var gaps []struct{ Path, Expression, Context, Reason string }
	data, err := os.ReadFile(filepath.Join(configDir, "known-call-gaps.json"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err == nil {
		if err := json.Unmarshal(data, &gaps); err != nil {
			t.Fatal(err)
		}
	}
	expected := map[string]string{}
	for _, gap := range gaps {
		data, err := os.ReadFile(filepath.Join(root, gap.Path))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		offset := 0
		if gap.Context != "" {
			offset = strings.Index(text, gap.Context)
			if offset < 0 {
				t.Fatal("gap context absent", gap)
			}
			text = gap.Context
		}
		if strings.Count(text, gap.Expression) != 1 || gap.Reason == "" {
			t.Fatal("gap must identify one source expression and its reason", gap)
		}
		start := offset + strings.Index(text, gap.Expression)
		at := oracle.Site{Path: gap.Path, Start: start, End: start + len(gap.Expression)}
		call, ok := o.Calls[at.Key()]
		if !ok || call.Class != "internal" {
			t.Fatal("known gap must remain an assessed compiler/reviewed target", at, call)
		}
		expected[at.Key()] = gap.Reason
	}
	for _, f := range e.Findings {
		if !strings.HasPrefix(f.Category, "missing_target/calls/") {
			continue
		}
		reason, ok := expected[f.Site.Key()]
		if !ok || f.Category != "missing_target/calls/localized" {
			t.Errorf("unexpected or silent call gap: %+v", f)
			continue
		}
		t.Logf("known call gap: %s: %s", f.Site.Key(), reason)
		delete(expected, f.Site.Key())
	}
	for key := range expected {
		t.Errorf("resolved known gap %s: review and remove its obsolete expectation", key)
	}
}

// Fixture measurements are intentionally separate from real repository rates.
// A passed regression contract may still have explicitly documented static gaps.
type fixtureResult struct {
	UnassessedCalls int         `json:"unassessedCalls"`
	ID              string      `json:"id"`
	Language        string      `json:"language"`
	Status          string      `json:"status"`
	Contracts       string      `json:"contracts,omitempty"`
	Documents       int         `json:"documents"`
	Evaluation      *evaluation `json:"evaluation,omitempty"`
}

func (r *fixtureResult) measure(o *oracle.Snapshot, a observed, documents int) evaluation {
	e := evaluate(o, a)
	r.Documents = documents
	r.Status = "measured"
	r.Evaluation = &e
	// Count source sites once. Unresolved graph edges can describe those
	// same sites, including multiple candidates for a single call.
	r.UnassessedCalls = len(o.Calls) - e.Bindings[cg.Calls].Expected
	return e
}

func writeFixtureSummary(t *testing.T, dir string, results []fixtureResult, status string) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(dir, "summary.json"), struct {
		Status   string          `json:"status"`
		Fixtures []fixtureResult `json:"fixtures"`
	}{status, results})
	var text strings.Builder
	fmt.Fprintf(&text, "# Semantic fixtures\n\nStatus: %s. Fixed examples, separate from repository accuracy. Passing contracts do not erase known call gaps.\n\n| Case | State | Contracts | Call targets | Localized missing | Unassessed call sites | Evidence |\n|---|---|---|---|---|---|---|\n", status)
	for _, r := range results {
		if r.Evaluation == nil {
			fmt.Fprintf(&text, "| %s | %s | — | — | — | — | — |\n", r.ID, r.Status)
			continue
		}
		b := r.Evaluation.Bindings[cg.Calls]
		fmt.Fprintf(&text, "| %s | %s | %s | %d/%d | %d | %d | [%s](%s/result.json) |\n", r.ID, r.Status, r.Contracts, b.Hit, b.Expected, b.LocalizedMissing, r.UnassessedCalls, r.ID, r.ID)
	}
	if err := os.WriteFile(filepath.Join(dir, "summary.md"), []byte(text.String()), 0644); err != nil {
		t.Fatal(err)
	}
}

// +case=The summary counts one dynamic source site even when two candidate
// edges are unassessed, and distinguishes fixtures of the same language.
// +link=component://docs/verifier/cases.md#固定语义场景
func TestCaseEvidence(t *testing.T) {
	site := oracle.Site{Path: "main.go", Start: 12, End: 15}
	o := &oracle.Snapshot{Calls: map[string]oracle.Occurrence{site.Key(): {Site: site, Class: "runtime_dispatch"}}}
	a := observed{}
	for _, target := range []string{"one", "two"} {
		a.Relations = append(a.Relations, cg.Relation{Source: "caller", Target: target, Kind: cg.Calls, Confidence: cg.Constrained, Location: cg.Location{Path: site.Path, StartByte: site.Start, EndByte: site.End}})
	}
	results := []fixtureResult{{ID: "go/calls/first", Language: "go"}, {ID: "go/calls/second", Language: "go"}}
	for i := range results {
		r := &results[i]
		e := r.measure(o, a, 1)
		if r.UnassessedCalls != 1 || e.Unassessed["calls/unresolved_oracle"] != 2 {
			t.Fatalf("sites=%d unassessed=%v", r.UnassessedCalls, e.Unassessed)
		}
	}
	dir := t.TempDir()
	writeFixtureSummary(t, dir, results, "measured")
	data, err := os.ReadFile(filepath.Join(dir, "summary.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if !strings.Contains(string(data), "| 1 | ["+r.ID+"]("+r.ID+"/result.json)") {
			t.Fatalf("missing case evidence for %s: %s", r.ID, data)
		}
	}
}

func semanticBuildReport(r analysis.GraphReport) analysis.GraphReport {
	r.Analysis.Duration = 0
	r.Selection.Duration = 0
	r.Publication.Duration = 0
	return r
}
