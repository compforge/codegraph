package engine

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Both submission routes publish the three levels before any query, even if a result budget is smaller than the graph.
// +link=component://docs/analysis.md
func TestBuildPublishesGraphLevels(t *testing.T) {
	opts := Options{ModulePath: "example.org/demo", MaxResultRows: 1}
	docs := documents(fixture(), "main.go", "lib/work.go", "helper.go")
	batch, _, err := Analyze(t.Context(), "levels", docs, opts)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewBatch("levels", opts)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExtractor(t, nil)
	for _, doc := range docs {
		if err := b.Add(extractTestFacts(t, e, doc.Path, string(doc.Content))); err != nil {
			t.Fatal(err)
		}
	}
	explicit, _, err := b.Analyze(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []*graph.Graph{batch, explicit} {
		entry := g.Find("main.go", pkg.Function, "Entry")[0].ID
		work := g.Find("lib/work.go", pkg.Function, "Work")[0].ID
		files := proofIDs(g.DocumentDependencies(), graph.DocumentID("main.go"), graph.DocumentID("lib/work.go"))
		dirs := proofIDs(g.DirectoryDependencies(), graph.DirectoryID("."), graph.DirectoryID("lib"))
		if len(files) != 2 || files[0] == files[1] || !slices.Equal(files, dirs) {
			t.Fatalf("parallel proofs not shared: %v %v", files, dirs)
		}
		for _, id := range dirs {
			r := proofByID(t, g, id)
			if r.Kind != pkg.Calls || r.Source != entry || r.Target != work || !symbolEndpoints(g, r) {
				t.Fatal("missing publication evidence", id)
			}
		}
		if rows, err := g.Query(t.Context(), `MATCH (:Document)-[d:depends_on]->(:Document) RETURN d`, nil); !errors.Is(err, ErrQueryBudget) || rows != nil {
			t.Fatalf("query limit: %v %v", rows, err)
		}
	}
}

// +case=Additional documents rebind every level in the next publication without changing an earlier snapshot.
func TestLevelsAcrossPublications(t *testing.T) {
	b, err := NewBatch("versions", Options{ModulePath: "example.org/demo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.addDocumentsSync(t.Context(), documents(fixture(), "main.go", "helper.go")...); err != nil {
		t.Fatal(err)
	}
	before := b.Result()
	const files = `MATCH (:Document)-[d:depends_on]->(:Document) WHERE 'calls' IN d.sourceKinds RETURN d ORDER BY d.id`
	const dirs = `MATCH (:Directory)-[d:depends_on]->(:Directory) WHERE 'calls' IN d.sourceKinds RETURN d`
	old := query(t, before, files, nil)
	if _, err = b.addDocumentsSync(t.Context(), documents(fixture(), "lib/work.go")...); err != nil {
		t.Fatal(err)
	}
	after := b.Result()
	if len(after.SymbolIDs()) <= len(before.SymbolIDs()) ||
		len(query(t, after, files, nil)) != len(old)+1 ||
		len(query(t, after, dirs, nil)) != 1 {
		t.Fatal("incomplete second publication")
	}
	if !reflect.DeepEqual(old, query(t, before, files, nil)) || len(query(t, before, dirs, nil)) != 0 {
		t.Fatal("earlier publication was changed")
	}
	if _, err := b.addDocumentsSync(t.Context(), Document{Path: "main.go", Content: []byte("package other")}); !errors.Is(err, ErrSnapshotChanged) || b.Result() != after {
		t.Fatalf("conflict replaced prior publication: %v", err)
	}
}

// +case=Within-file calls remain available as intermediate hops, but projected file adjacency never joins distinct declarations.
func TestIndexedDirectAndIndirectEvidence(t *testing.T) {
	docs := []Document{
		{Path: "main.go", Content: []byte("package app\nimport \"example.org/m/b\"\nimport \"example.org/m/c\"\nfunc Start(){b.B();c.C()}")},
		{Path: "b/b.go", Content: []byte("package b\nimport \"example.org/m/c\"\nfunc B(){next()}\nfunc next(){c.C()}")},
		{Path: "c/c.go", Content: []byte("package c\nfunc C(){}")},
	}
	g, _, err := Analyze(t.Context(), "paths", docs, Options{ModulePath: "example.org/m"})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH p=(:Function {name:'Start'})-[:calls*1..3]->(:Function {name:'C'}) RETURN p`, nil)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	lengths := []int{len(rows[0]["p"].(pkg.Path).Relations), len(rows[1]["p"].(pkg.Path).Relations)}
	slices.Sort(lengths)
	if !slices.Equal(lengths, []int{1, 3}) {
		t.Fatal(lengths)
	}
	direct := query(t, g, `MATCH (:Directory {path:'.'})-[r:depends_on]->(:Directory {path:'c'}) RETURN r`, nil)
	if len(direct) != 1 || len(direct[0]["r"].(pkg.Relation).SourceRelationIDs) != 1 {
		t.Fatal(direct)
	}
}

// +case=The consumer imports only the producer. Both model dependencies
// must come from the proven member reads, including the early-return path.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestFlowConditionEvidenceAcrossLevels(t *testing.T) {
	for _, guard := range []string{"r.ok", "'value' in r"} {
		docs := []Document{
			{Path: "ok/result.ts", Content: []byte("export interface Success { ok:true; value:string }")},
			{Path: "fail/result.ts", Content: []byte("export interface Failure { ok:false; error:string }")},
			{Path: "api/read.ts", Content: []byte("import type {Success} from '../ok/result'; import type {Failure} from '../fail/result'; export function read():Success|Failure { throw 0 }")},
			{Path: "app/use.ts", Content: []byte("import {read} from '../api/read'; export function run(){ const r=read(); if(" + guard + ") return r.value; return r.error }")},
		}
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			g, _, err := Analyze(t.Context(), "flow", docs, Options{Level: level, Admission: AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			found := map[string]int{}
			for _, r := range g.Relations() {
				id := r.ID
				if r.Kind != pkg.Reads || r.Location.Path != "app/use.ts" {
					continue
				}
				target, _ := g.Node(r.Target)
				dir := map[string]string{"value": "ok", "error": "fail"}[target.Name]
				if dir == "" {
					continue
				}
				found[target.Name]++
				files := proofIDs(g.DocumentDependencies(), graph.DocumentID("app/use.ts"), graph.DocumentID(dir+"/result.ts"))
				dirs := proofIDs(g.DirectoryDependencies(), graph.DirectoryID("app"), graph.DirectoryID(dir))
				if r.Confidence != pkg.Constrained || !symbolEndpoints(g, r) || !slices.Contains(files, id) || !slices.Contains(dirs, id) {
					t.Fatalf("%s %s missing shared evidence for %v", level, guard, r)
				}
			}
			if found["value"] != 1 || found["error"] != 1 {
				t.Fatalf("%s %s reads %v", level, guard, found)
			}
		}
	}
}

// +case=Adding a package declaration rebinds a predeclared name in the
// next publication. The earlier graph retains the builtin resolution.
// +link=component://docs/frontend/go.md#引用与类型线索
func TestGoBuiltinRebinding(t *testing.T) {
	app := Document{Path: "app.go", Content: []byte(`package p; func Size() int { return len("abc") }`)}
	def := Document{Path: "defs.go", Content: []byte(`package p; func len(string) int { return 7 }`)}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			b, r, err := buildTestBuilder(t.Context(), "builtin", []Document{app}, Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			before := b.Result()
			builtin := pkg.ResolutionCount{Resolution: pkg.Resolution{Origin: pkg.OriginBuiltin, Status: pkg.StatusResolved}, Count: 1}
			if len(r.Gaps()) != 0 || r.Analysis.Uses != 1 || !slices.Equal(r.Analysis.Resolutions, []pkg.ResolutionCount{builtin}) {
				t.Fatalf("builtin: %+v", r)
			}
			if level == analysis.O1 && r.Publication.References != 0 || level == analysis.O2 && r.Publication.References != 1 {
				t.Fatalf("builtin navigation: %+v", r.Publication)
			}
			r, err = b.addDocumentsSync(t.Context(), def)
			if err != nil {
				t.Fatal(err)
			}
			after := b.Result()
			rebound := pkg.ResolutionCount{Resolution: pkg.Resolution{Origin: pkg.OriginRepository, Status: pkg.StatusResolved}, Count: 1, CrossDocument: 1}
			if len(r.Gaps()) != 0 || !slices.Equal(r.Analysis.Resolutions, []pkg.ResolutionCount{rebound}) {
				t.Fatalf("rebound: %+v", r)
			}
			entry := after.Find(app.Path, pkg.Function, "Size")[0].ID
			target := after.Find(def.Path, pkg.Function, "len")[0].ID
			calls := after.RelationsFrom(entry, pkg.Calls)
			if len(calls) != 1 || calls[0].Target != target || !slices.Equal(calls[0].Evidence, []pkg.Evidence{{Basis: "package_function", Confidence: pkg.Exact}}) {
				t.Fatalf("rebound call: %+v", calls)
			}
			files := proofIDs(after.DocumentDependencies(), graph.DocumentID(app.Path), graph.DocumentID(def.Path))
			if !symbolEndpoints(after, calls[0]) || !slices.Equal(files, []string{calls[0].ID}) || len(after.DirectoryDependencies()) != 0 {
				t.Fatalf("same-package dependency: calls %v, files %v, directories %v", calls, files, after.DirectoryDependencies())
			}
			if !slices.Equal(before.Report().Analysis.Resolutions, []pkg.ResolutionCount{builtin}) || len(before.RelationsFrom(entry, pkg.Calls)) != 0 ||
				len(before.DocumentDependencies()) != 0 || len(before.Find(def.Path, pkg.Function, "len")) != 0 {
				t.Fatal("supplement changed the builtin publication")
			}
		})
	}
}

func proofIDs(edges []pkg.Relation, source, target string) []string {
	for _, edge := range edges {
		if edge.Source == source && edge.Target == target {
			return edge.SourceRelationIDs
		}
	}
	return nil
}
func proofByID(t *testing.T, g *graph.Graph, id string) pkg.Relation {
	t.Helper()
	for _, r := range g.Relations() {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("missing relation %s", id)
	return pkg.Relation{}
}
func symbolEndpoints(g *graph.Graph, r pkg.Relation) bool {
	ids := g.SymbolIDs()
	return slices.Contains(ids, r.Source) && slices.Contains(ids, r.Target)
}
