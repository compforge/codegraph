package evaluation_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

type callQuery struct {
	Goal   string `json:"goal"`
	Path   string `json:"path"`
	Symbol string `json:"symbol"`
}

type documentWork struct {
	ElapsedNS int64 `json:"elapsedNs"`
	Reads     int   `json:"reads"`
	Distinct  int   `json:"distinct"`
	Compiled  int   `json:"compiled"`
}

type queryRun struct {
	documentWork
	Publications       int             `json:"publications"`
	PublishedDocuments int             `json:"publishedDocuments"`
	FirstEdge          *documentWork   `json:"firstEdge"`
	Matched            int             `json:"matched"`
	Extra              int             `json:"extra"`
	Status             analysis.Status `json:"status"`
}

type queryResult struct {
	callQuery
	Level        analysis.Level `json:"level"`
	MaxDocuments int            `json:"maxDocuments"`
	Expected     int            `json:"expected"`
	Cold         queryRun       `json:"cold"`
	Repeat       queryRun       `json:"repeat"`
}

type querySource struct {
	docs  map[string]cg.Document
	reads int
	seen  map[string]bool
}

func (s *querySource) ReadDocument(_ context.Context, name string) (cg.Document, error) {
	doc, ok := s.docs[name]
	if !ok {
		return cg.Document{}, fmt.Errorf("unknown document %q", name)
	}
	s.reads++
	s.seen[name] = true
	return doc, nil
}

func (s *querySource) work(r analysis.Report, start time.Time) documentWork {
	return documentWork{ElapsedNS: time.Since(start).Nanoseconds(), Reads: s.reads, Distinct: len(s.seen), Compiled: len(r.Documents)}
}

func querySession(t *testing.T, snapshot string, docs []cg.Document, opts cg.Options) (*cg.Session, *querySource) {
	t.Helper()
	input := analysis.Snapshot{ID: snapshot}
	source := &querySource{docs: map[string]cg.Document{}, seen: map[string]bool{}}
	for _, d := range docs {
		input.Documents = append(input.Documents, d.Path)
		source.docs[d.Path] = d
	}
	session, err := cg.NewSession(input, source, opts)
	if err != nil {
		t.Fatal(err)
	}
	return session, source
}

func allCalls(t *testing.T, snapshot string, docs []cg.Document, opts cg.Options) *cg.Graph {
	t.Helper()
	session, _ := querySession(t, snapshot, docs, opts)
	defer session.Release()
	g, r, err := session.Analyze(t.Context(), analysis.Request{Goal: analysis.All, Level: opts.Level, InitialBatchSize: len(docs)})
	if err != nil || r.Status != analysis.Complete || len(r.Documents) != len(docs) {
		t.Fatalf("All %s: %s, %d/%d documents, %v", opts.Level, r.Status, len(r.Documents), len(docs), err)
	}
	return g
}

func (q callQuery) calls(g *cg.Graph, id string) []cg.Relation {
	if q.Goal == "callers" {
		return g.RelationsTo(id, cg.Calls)
	}
	return g.RelationsFrom(id, cg.Calls)
}

// Document limits cover both published paths (including cache hits) and
// scan-only reads. Other budget errors must fail the measurement.
func (s *querySource) atDocumentLimit(r analysis.Report, limit int, err error) bool {
	var other *cg.BuildBudgetError
	if limit >= len(s.docs) || r.Status != analysis.Partial || !errors.Is(err, cg.ErrBuildBudget) || errors.As(err, &other) {
		return false
	}
	count := len(s.seen)
	for _, name := range r.Documents {
		if !s.seen[name] {
			count++
		}
	}
	return count == limit
}

func (run *queryRun) observe(work documentWork, calls []cg.Relation, expected map[string]bool) {
	// Publications replace each other. Only the first hit persists across batches.
	run.Publications++
	run.PublishedDocuments += work.Compiled
	run.Matched, run.Extra = 0, 0
	for _, edge := range calls {
		if expected[edge.ID] {
			run.Matched++
		} else {
			run.Extra++
		}
	}
	if run.FirstEdge == nil && run.Matched > 0 {
		run.FirstEdge = &work
	}
}

// +spec=Only a published call with the same relation identity as All counts toward coverage.
// +link=component://docs/verifier/corpus.md#按需调度评测
func (q callQuery) measure(t *testing.T, snapshot string, docs []cg.Document, opts cg.Options, all *cg.Graph) queryResult {
	t.Helper()
	goal, ok := map[string]analysis.Goal{"callers": analysis.Callers, "callees": analysis.Callees}[q.Goal]
	if !ok {
		t.Fatalf("unknown call goal %q", q.Goal)
	}
	nodes := all.Find(q.Path, cg.Function, q.Symbol)
	if len(nodes) != 1 || nodes[0].NameLocation == nil {
		t.Fatalf("need one named declaration for %+v, found %d", q, len(nodes))
	}
	n := nodes[0]
	expected := map[string]bool{}
	want := q.calls(all, n.ID)
	for _, r := range want {
		expected[r.ID] = true
	}
	if len(expected) == 0 {
		t.Fatalf("no All calls for %+v at %s", q, opts.Level)
	}
	req := analysis.Request{Goal: goal, Level: opts.Level, Roots: []analysis.Root{analysis.SymbolRoot(q.Path, n.NameLocation.StartByte)}}
	session, source := querySession(t, snapshot, docs, opts)
	defer session.Release()
	run := func(mode string) (result queryRun) {
		source.reads = 0
		clear(source.seen)
		start := time.Now()
		g, report, err := session.Stream(t.Context(), req, func(g *cg.Graph, r analysis.Report) {
			if r.SubjectID != n.ID {
				t.Fatalf("%+v: subject %q, want %q", q, r.SubjectID, n.ID)
			}
			result.observe(source.work(r, start), q.calls(g, n.ID), expected)
		})
		if (err != nil || report.Status != analysis.Complete) && !source.atDocumentLimit(report, opts.MaxDocuments, err) {
			t.Fatalf("%+v %s limit=%d: %s, %v", q, opts.Level, opts.MaxDocuments, report.Status, err)
		}
		// A reverse scan may read more sources after its last publication.
		result.documentWork = source.work(report, start)
		result.Status = report.Status
		// +spec=Complete queries must preserve All's call sites, confidence
		// and evidence. Partial publications only contribute measurements.
		// +link=component://docs/verifier/corpus.md#按需调度评测
		if report.Status != analysis.Complete {
			return result
		}
		got := q.calls(g, n.ID)
		if len(got) != len(want) {
			t.Errorf("%+v %s limit=%d %s: %d calls, All has %d", q, opts.Level, opts.MaxDocuments, mode, len(got), len(want))
			return result
		}
		for i := range want {
			if !reflect.DeepEqual(got[i], want[i]) {
				t.Errorf("%+v %s limit=%d %s: call %d=%+v, All=%+v", q, opts.Level, opts.MaxDocuments, mode, i, got[i], want[i])
				break
			}
		}
		return result
	}
	row := queryResult{callQuery: q, Level: opts.Level, MaxDocuments: opts.MaxDocuments, Expected: len(expected)}
	row.Cold = run("cold")
	row.Repeat = run("repeat")
	return row
}

// +case=Compare fresh and repeated call queries with an isolated All graph at the same level.
// +link=component://docs/verifier/corpus.md#按需调度评测
func TestSchedulerCorpus(t *testing.T) {
	if *corpusNames == "" {
		t.Skip("opt-in corpus: make test-scheduler")
	}
	for _, repo := range selectedRepositories(t) {
		t.Run(repo.Name, func(t *testing.T) {
			if repo.Language != "typescript" {
				t.Skip("requires a TypeScript profile")
			}
			measureScheduler(t, repo)
		})
	}
}

func measureScheduler(t *testing.T, repo repository) {
	data, err := os.ReadFile(repo.file("scheduler.json"))
	if err != nil {
		t.Fatal(err)
	}
	var queries []callQuery
	if err := json.Unmarshal(data, &queries); err != nil {
		t.Fatal(err)
	}
	if len(queries) == 0 {
		t.Fatal("no scheduler queries")
	}
	docs, _, opts := typeScriptInputs(t, repo)
	var results []queryResult
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts.Level = level
		all := allCalls(t, repo.Commit, docs, opts)
		for _, q := range queries {
			for _, limit := range []int{8, 32, len(docs)} {
				config := opts
				config.MaxDocuments = limit
				row := q.measure(t, repo.Commit, docs, config, all)
				results = append(results, row)
				t.Logf("%s %s %s limit=%d matched=%d/%d extra=%d first=%+v cold=%+v repeat=%+v",
					level, q.Goal, q.Symbol, limit, row.Cold.Matched, row.Expected, row.Cold.Extra,
					row.Cold.FirstEdge, row.Cold.documentWork, row.Repeat.documentWork)
			}
		}
	}
	dir := filepath.Join(*reportDir, repo.Name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(dir, "scheduler.json"), map[string]any{
		"revision":        gitOutput(t, "rev-parse", "HEAD"),
		"sourceSHA256":    sourceHash(t),
		"evaluatorSHA256": evaluatorHash(t, repo),
		"snapshot":        repo.Commit,
		"documents":       len(docs),
		"results":         results,
	})
}

func TestSchedulerPublicationCoverage(t *testing.T) {
	expected := map[string]bool{"call": true}
	var run queryRun
	run.observe(documentWork{Reads: 1, Compiled: 1}, []cg.Relation{{ID: "other"}}, expected)
	if run.FirstEdge != nil || run.Extra != 1 || run.Matched != 0 {
		t.Fatalf("unrelated call counted as a hit: %+v", run)
	}
	run.observe(documentWork{Reads: 3, Compiled: 2}, []cg.Relation{{ID: "call"}}, expected)
	run.observe(documentWork{Reads: 5, Compiled: 3}, nil, expected)
	if run.Publications != 3 || run.PublishedDocuments != 6 {
		t.Fatalf("unexpected publication work: %+v", run)
	}
	if run.FirstEdge == nil || run.FirstEdge.Reads != 3 || run.Matched != 0 || run.Extra != 0 {
		t.Fatalf("final publication retained a stale edge or lost first hit: %+v", run)
	}
}

// +case=Two call sites to the same function count twice. Index-only reads and cached facts do not change the denominator.
func TestSchedulerMeasurement(t *testing.T) {
	docs := []cg.Document{
		{Path: "api.ts", Content: []byte("export function save() {}")},
		{Path: "use.ts", Content: []byte("import {save} from './api'; export function run(){ save(); save() }")},
		{Path: "other.ts", Content: []byte("export function unrelated() {}")},
	}
	opts := corpusOptions("")
	opts.Level = analysis.O1
	all := allCalls(t, "fixture", docs, opts)
	for _, q := range []callQuery{
		{Goal: "callers", Path: "api.ts", Symbol: "save"},
		{Goal: "callees", Path: "use.ts", Symbol: "run"},
	} {
		t.Run(q.Goal, func(t *testing.T) {
			config := opts
			config.MaxDocuments = 1
			limited := q.measure(t, "fixture", docs, config, all)
			for _, run := range []queryRun{limited.Cold, limited.Repeat} {
				if run.ElapsedNS <= 0 || run.Status != analysis.Partial || run.FirstEdge != nil || run.Matched != 0 || run.Compiled != 1 {
					t.Fatalf("root alone cannot establish the cross-file call: %+v", run)
				}
			}
			full := q.measure(t, "fixture", docs, opts, all)
			for _, run := range []queryRun{full.Cold, full.Repeat} {
				if run.Status != analysis.Complete || full.Expected != 2 || run.Matched != 2 || run.Extra != 0 || run.Compiled != 2 || run.FirstEdge == nil || run.FirstEdge.Compiled != 2 {
					t.Fatalf("want both call sites with two compiled documents: %+v", full)
				}
			}
			want := 2
			if q.Goal == "callers" {
				want = len(docs)
			}
			if full.Cold.Distinct != want || full.Cold.Reads < want || full.Repeat.Reads != 0 || full.Repeat.FirstEdge.Reads != 0 {
				t.Fatalf("unexpected source work: %+v", full)
			}
		})
	}
}
