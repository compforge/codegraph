package codegraph

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/backend/emission"
)

// +case=Both submission routes publish the three levels before any query, even if a result budget is smaller than the graph.
// +link=component://docs/build.md
func TestBuildPublishesGraphLevels(t *testing.T) {
	opts := Options{ModulePath: "example.org/demo", MaxResultRows: 1}
	docs := documents(fixture(), "main.go", "lib/work.go", "helper.go")
	batch, _, err := Build(t.Context(), "levels", docs, opts)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewBuilder("levels", opts)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExtractor(t, nil)
	for _, doc := range docs {
		if err := b.Add(extractTestFacts(t, e, doc.Path, string(doc.Content))); err != nil {
			t.Fatal(err)
		}
	}
	explicit, _, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []*Graph{batch, explicit} {
		entry := g.Find("main.go", Function, "Entry")[0].ID
		work := g.Find("lib/work.go", Function, "Work")[0].ID
		symbols := g.levels.symbols.outgoing[entry][directEdge[SymbolRelationKind]{work, SymbolCalls}]
		files := g.levels.documents.outgoing[DocumentID("main.go")][directEdge[DocumentRelationKind]{DocumentID("lib/work.go"), DocumentDependsOn}]
		dirs := g.levels.directories.outgoing[DirectoryID(".")][directEdge[DirectoryRelationKind]{DirectoryID("lib"), DirectoryDependsOn}]
		if len(symbols) != 2 || !reflect.DeepEqual(symbols, files) || !reflect.DeepEqual(files, dirs) {
			t.Fatalf("parallel proofs not shared: %v %v %v", symbols, files, dirs)
		}
		for _, id := range dirs {
			r := g.relations[id]
			if r.Kind != Calls || r.Source != entry || r.Target != work {
				t.Fatal("missing publication evidence", id)
			}
		}
		if g.store != nil {
			t.Fatal("building direct edges initialized Cypher")
		}
		if rows, err := g.Query(t.Context(), `MATCH (:Document)-[d:depends_on]->(:Document) RETURN d`, nil); !errors.Is(err, ErrQueryBudget) || rows != nil {
			t.Fatalf("query limit: %v %v", rows, err)
		}
	}
}

// +case=Additional documents rebind every level in the next publication without changing an earlier snapshot.
func TestLevelsAcrossPublications(t *testing.T) {
	b, err := NewBuilder("versions", Options{ModulePath: "example.org/demo"})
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
	if len(after.levels.symbols.nodes) <= len(before.levels.symbols.nodes) ||
		len(query(t, after, files, nil)) != len(old)+1 ||
		len(query(t, after, dirs, nil)) != 1 {
		t.Fatal("incomplete second publication")
	}
	if !reflect.DeepEqual(old, query(t, before, files, nil)) || len(query(t, before, dirs, nil)) != 0 {
		t.Fatal("earlier publication was changed")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if g, err := newGraph(ctx, after.snapshot, b.opts, emission.Output{Nodes: after.nodes, Relations: after.relations, Parents: after.parents}, after.report); !errors.Is(err, context.Canceled) || g != nil {
		t.Fatalf("canceled assembly: %v %v", g, err)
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
	g, _, err := Build(t.Context(), "paths", docs, Options{ModulePath: "example.org/m"})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH p=(:Function {name:'Start'})-[:calls*1..3]->(:Function {name:'C'}) RETURN p`, nil)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	lengths := []int{len(rows[0]["p"].(Path).Relations), len(rows[1]["p"].(Path).Relations)}
	slices.Sort(lengths)
	if !slices.Equal(lengths, []int{1, 3}) {
		t.Fatal(lengths)
	}
	direct := query(t, g, `MATCH (:Directory {path:'.'})-[r:depends_on]->(:Directory {path:'c'}) RETURN r`, nil)
	if len(direct) != 1 || len(direct[0]["r"].(Relation).SourceRelationIDs) != 1 {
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
		for _, level := range []AnalysisLevel{O1, O2} {
			g, _, err := Build(t.Context(), "flow", docs, Options{Level: level, Admission: AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			found := map[string]int{}
			for id, r := range g.relations {
				if r.Kind != Reads || r.Location.Path != "app/use.ts" {
					continue
				}
				target := g.nodes[r.Target]
				dir := map[string]string{"value": "ok", "error": "fail"}[target.Name]
				if dir == "" {
					continue
				}
				found[target.Name]++
				symbols := g.levels.symbols.outgoing[r.Source][directEdge[SymbolRelationKind]{r.Target, SymbolReads}]
				files := g.levels.documents.outgoing[DocumentID("app/use.ts")][directEdge[DocumentRelationKind]{DocumentID(dir + "/result.ts"), DocumentDependsOn}]
				dirs := g.levels.directories.outgoing[DirectoryID("app")][directEdge[DirectoryRelationKind]{DirectoryID(dir), DirectoryDependsOn}]
				if r.Confidence != Constrained || !slices.Contains(symbols, id) || !slices.Contains(files, id) || !slices.Contains(dirs, id) {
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
	for _, level := range []AnalysisLevel{O1, O2} {
		t.Run(string(level), func(t *testing.T) {
			b, r, err := buildTestBuilder(t.Context(), "builtin", []Document{app}, Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			before := b.Result()
			builtin := ResolutionCount{Resolution: Resolution{Origin: OriginBuiltin, Status: StatusResolved}, Count: 1}
			if len(r.Gaps()) != 0 || r.Analysis.Uses != 1 || !slices.Equal(r.Analysis.Resolutions, []ResolutionCount{builtin}) {
				t.Fatalf("builtin: %+v", r)
			}
			if level == O1 && r.Publication.References != 0 || level == O2 && r.Publication.References != 1 {
				t.Fatalf("builtin navigation: %+v", r.Publication)
			}
			r, err = b.addDocumentsSync(t.Context(), def)
			if err != nil {
				t.Fatal(err)
			}
			after := b.Result()
			rebound := ResolutionCount{Resolution: Resolution{Origin: OriginRepository, Status: StatusResolved}, Count: 1, CrossDocument: 1}
			if len(r.Gaps()) != 0 || !slices.Equal(r.Analysis.Resolutions, []ResolutionCount{rebound}) {
				t.Fatalf("rebound: %+v", r)
			}
			entry := after.Find(app.Path, Function, "Size")[0].ID
			target := after.Find(def.Path, Function, "len")[0].ID
			calls := after.RelationsFrom(entry, Calls)
			if len(calls) != 1 || calls[0].Target != target || !slices.Equal(calls[0].Evidence, []Evidence{{Basis: "package_function", Confidence: Exact}}) {
				t.Fatalf("rebound call: %+v", calls)
			}
			files := after.levels.documents.outgoing[DocumentID(app.Path)][directEdge[DocumentRelationKind]{DocumentID(def.Path), DocumentDependsOn}]
			symbols := after.levels.symbols.outgoing[entry][directEdge[SymbolRelationKind]{target, SymbolCalls}]
			if !slices.Equal(symbols, []string{calls[0].ID}) || !slices.Equal(files, symbols) || len(after.levels.directories.outgoing) != 0 {
				t.Fatalf("same-package dependency: symbols %v, files %v, directories %v", symbols, files, after.levels.directories.outgoing)
			}
			if !slices.Equal(before.Report().Analysis.Resolutions, []ResolutionCount{builtin}) || len(before.RelationsFrom(entry, Calls)) != 0 ||
				len(before.levels.documents.outgoing) != 0 || len(before.Find(def.Path, Function, "len")) != 0 {
				t.Fatal("supplement changed the builtin publication")
			}
		})
	}
}
