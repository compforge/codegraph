package codegraph

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/compforge/codegraph/internal/backend/emission"
	"github.com/compforge/codegraph/internal/backend/identity"
	"github.com/compforge/codegraph/internal/graphstore"
	"github.com/compforge/codegraph/pkg/analysis"
)

func TestSourceGraph(t *testing.T) {
	g := built(t, Options{})
	rows := query(t, g, `MATCH (f:Document)-[:declares]->(a:Function {name:'Entry'})-[r:calls]->(b:Function {name:'Work'}) RETURN f,r,b`, nil)
	if len(rows) != 2 {
		t.Fatalf("calls=%v", rows)
	}
	a, b := rows[0]["r"].(Relation), rows[1]["r"].(Relation)
	if a.ID == b.ID || a.Location.StartByte == b.Location.StartByte {
		t.Fatalf("parallel calls collapsed: %+v %+v", a, b)
	}
	if a.Confidence != Exact || a.Evidence[0].Basis != "imported_function" {
		t.Fatal(a)
	}
	a.Evidence[0].Basis = "changed"
	if b.Evidence[0].Basis != "imported_function" {
		t.Fatal("call results share mutable evidence")
	}
	for _, call := range g.RelationsFrom(a.Source, Calls) {
		if call.ID == a.ID && call.Evidence[0].Basis != "imported_function" {
			t.Fatal("query modified stored evidence")
		}
	}
	if rows[0]["f"].(Node).Kind != DocumentNodeKind || rows[0]["b"].(Node).Name != "Work" {
		t.Fatal(rows)
	}
	properties := query(t, g, `MATCH (:Document)-[:declares]->(a:Function {name:'Entry'})-[r:calls]->(b:Function {name:'Work'}) RETURN r.id AS id, r.confidence AS confidence, properties(r) AS props`, nil)
	for _, row := range properties {
		if row["confidence"] != "exact" || row["id"] == nil {
			t.Fatal(row)
		}
		if row["props"].(map[string]any)["id"] != row["id"] {
			t.Fatal("relationship property projection lost identity", row)
		}
	}
	paths := query(t, g, `MATCH p=(a:Function {name:'Entry'})-[:calls*1..2]->(b:Function {name:'End'}) WHERE all(r IN relationships(p) WHERE r.confidence = $confidence) RETURN p, length(p) AS hops`, map[string]any{"confidence": "exact"})
	if len(paths) != 2 {
		t.Fatal(paths)
	}
	for _, row := range paths {
		p := row["p"].(Path)
		if len(p.Nodes) != 3 || len(p.Relations) != 2 || row["hops"] != int64(2) {
			t.Fatal(row)
		}
	}
	cycles := query(t, g, `MATCH p=(a:Function {name:'helper'})-[:calls*1..3]->(a) RETURN p`, nil)
	if len(cycles) != 1 {
		t.Fatal(cycles)
	}
	imports := query(t, g, `MATCH (f:Document {path:'main.go'})-[r:imports]->(:Package)<-[:declares]-(d:Document) RETURN d.path AS path`, nil)
	if len(imports) != 1 || imports[0]["path"] != "lib/work.go" {
		t.Fatal(imports)
	}
	tests := query(t, g, `MATCH (t:Function)-[:calls*1..3]->(b:Function {name:'End'}) WHERE 'case' IN t.markers RETURN DISTINCT t.name AS name`, nil)
	if len(tests) != 2 {
		t.Fatal(tests)
	} // Entry itself and TestEntry both have case markers.
}

func TestMarkerRoundTrip(t *testing.T) {
	g := built(t, Options{})
	rows := query(t, g, `MATCH (n:Function {name:'Entry'}) RETURN n, n.spec AS specs, n.markerData AS data`, nil)
	n := rows[0]["n"].(Node)
	if len(n.Markers) != 5 {
		t.Fatal(n)
	}
	var markers []Marker
	if err := json.Unmarshal([]byte(rows[0]["data"].(string)), &markers); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(markers, n.Markers) {
		t.Fatal(markers, n.Markers)
	}
	if n.Markers[0].Location.Line != 3 || n.Markers[0].Text != "review keeps source evidence" {
		t.Fatal(n.Markers)
	}
	n.Markers[0].Text = "mutated"
	for _, n := range g.Nodes() {
		for _, m := range n.Markers {
			if m.Text == "mutated" {
				t.Fatal("query result aliases graph")
			}
		}
	}
}

func TestExtendAndSnapshotIdentity(t *testing.T) {
	ctx := context.Background()
	source := fixture()
	g, r, err := buildTestBuilder(ctx, "rev-A", documents(source, "main.go"), Options{ModulePath: "example.org/demo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Gaps()) == 0 {
		t.Fatal("unloaded imports/calls reported complete")
	}
	r, err = g.addDocumentsSync(ctx, documents(source, "helper.go", "lib/work.go")...)
	if err != nil || len(r.Gaps()) != 0 {
		t.Fatal(r, err)
	}
	nodes, edges := g.Result().Nodes(), g.Result().Relations()
	r, err = g.addDocumentsSync(ctx, documents(source, "main.go", "helper.go", "lib/work.go")...)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(nodes, g.Result().Nodes()) || !reflect.DeepEqual(edges, g.Result().Relations()) {
		t.Fatal("re-add changed identities")
	}
	source["main.go"] = &fstest.MapFile{Data: []byte("package app\nfunc Changed(){}")}
	if _, err = g.addDocumentsSync(ctx, documents(source, "main.go")...); !errors.Is(err, ErrSnapshotChanged) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(nodes, g.Result().Nodes()) {
		t.Fatal("failed batch changed graph")
	}
	fresh, _, err := Analyze(ctx, "rev-B", documents(source, "main.go"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(query(t, fresh, `MATCH (n:Function {name:'Changed'}) RETURN n`, nil)) != 1 {
		t.Fatal("new snapshot not built")
	}
}

func TestExpansionAndScope(t *testing.T) {
	for _, tc := range []struct {
		name     string
		scope    []string
		files    int
		complete bool
	}{
		{"local", nil, 3, true}, {"restricted", []string{"main.go", "helper.go"}, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, r, err := Analyze(context.Background(), "rev", documents(fixture(), "main.go", "helper.go", "lib/work.go"), Options{ModulePath: "example.org/demo", Scope: tc.scope})
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Documents) != tc.files || (len(r.Gaps()) == 0) != tc.complete {
				t.Fatal(r)
			}
			if len(g.Nodes()) == 0 {
				t.Fatal("empty")
			}
		})
	}
}

func TestBuildFailuresAndBudget(t *testing.T) {
	ctx := context.Background()
	g := builtBuilder(t, Options{})
	bad := fstest.MapFS{"bad.go": {Data: []byte("package broken\nfunc (")}, "script.unknown-codegraph": {Data: []byte("def hello(): pass")}}
	r, err := g.addDocumentsSync(ctx, documents(bad, "bad.go", "script.unknown-codegraph")...)
	if err != nil {
		t.Fatal(err)
	}
	if (len(r.Gaps()) == 0) || len(r.Gaps()) != 2 {
		t.Fatal(r)
	}
	if _, err := g.addDocumentsSync(ctx, Document{Path: "../outside.go", Content: []byte("package p")}); err == nil {
		t.Fatal("path traversal accepted")
	}
	g2, err := NewBatch("rev", Options{MaxDocuments: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g2.addDocumentsSync(ctx, documents(fixture(), "main.go", "helper.go")...); !errors.Is(err, ErrBuildBudget) {
		t.Fatal(err)
	}
	if len(g2.Result().Nodes()) != 0 {
		t.Fatal("budget published partial graph")
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = g2.addDocumentsSync(ctx, documents(fixture(), "main.go")...); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestShadowingAndAmbiguity(t *testing.T) {
	source := fstest.MapFS{"a.go": {Data: []byte("package p\nfunc Target(){}\nfunc Entry(Target func()){Target()}\nfunc Invoke(){Dup()}\nfunc Dup(){}")}, "b.go": {Data: []byte("package p\nfunc Dup(){}")}}
	g, r, err := Analyze(context.Background(), "rev", documents(source, "a.go", "b.go"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Gaps()) == 0 {
		t.Fatal(r)
	}
	if len(query(t, g, `MATCH (:Function {name:'Entry'})-[:calls]->(n) RETURN n`, nil)) != 0 {
		t.Fatal("callback bound to package function")
	}
	rows := query(t, g, `MATCH (:Function {name:'Invoke'})-[r:calls]->(n) RETURN r.confidence AS confidence`, nil)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for _, r := range rows {
		if r["confidence"] != "constrained" {
			t.Fatal(rows)
		}
	}
}

func TestQueryBoundary(t *testing.T) {
	g := built(t, Options{})
	for _, q := range []string{
		`CREATE (:Function)`,
		`MATCH (n) DELETE n`,
		`MATCH (n) SET n.name='oops'`,
		`CALL db.labels()`,
		`MATCH (n) WHERE EXISTS { CALL db.labels() YIELD label } RETURN n`,
	} {
		if _, err := g.Query(context.Background(), q, nil); !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s: %v", q, err)
		}
	}
	for _, q := range []string{
		`MATCH p=(a)-[*]->(b) RETURN p`,
		`MATCH (a)-[*]->(b) DELETE b`,
		`MATCH p=(a)-[*1..99]->(b) RETURN p`,
		`MATCH p=(a)-[*1..4]->(b)-[*1..5]->(c) RETURN p`,
		`MATCH (n) RETURN [(n)-[*]->(m) | m]`,
		`MATCH (n) WHERE EXISTS { MATCH (n)-[*]->(m) } RETURN n`,
	} {
		if _, err := g.Query(context.Background(), q, nil); !errors.Is(err, ErrQueryBudget) {
			t.Errorf("%s: %v", q, err)
		}
	}
	rows := query(t, g, `RETURN 'CREATE (x)-[*]->(y)' AS literal`, nil)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.Query(ctx, `MATCH (n) RETURN n`, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	limited := built(t, Options{MaxResultRows: 1})
	rows, err := limited.Query(context.Background(), `MATCH (n) RETURN n`, nil)
	if !errors.Is(err, ErrQueryBudget) || rows != nil {
		t.Fatal(rows, err)
	}
}

func TestConcurrentReadersAndExtension(t *testing.T) {
	g := builtBuilder(t, Options{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 5 {
				if _, err := g.Result().Query(context.Background(), `MATCH (n:Function) RETURN n`, nil); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Go(func() {
		_, err := g.addDocumentsSync(context.Background(), documents(fixture(), "main.go")...)
		if err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
}

func TestOptions(t *testing.T) {
	if _, err := NewBatch("", Options{}); err == nil {
		t.Fatal("empty snapshot accepted")
	}
	if _, err := NewBatch("x", Options{MaxDocuments: -1}); err == nil {
		t.Fatal("negative limit accepted")
	}
	if _, err := NewBatch("x", Options{Scope: []string{"../"}}); err == nil {
		t.Fatal("invalid scope accepted")
	}
	if !fs.ValidPath("main.go") || !strings.HasPrefix(DocumentID("main.go"), "document:") {
		t.Fatal("file identity")
	}
}

func TestAllBuildBudgetsRollback(t *testing.T) {
	source := fstest.MapFS{
		"main.go": {Data: []byte("package p\nimport \"demo/a\"\nfunc Entry(){a.Work()}")},
		"a/a.go":  {Data: []byte("package a\nimport \"demo/b\"\nfunc Work(){b.End()}")},
		"b/b.go":  {Data: []byte("package b\nfunc End(){}")},
	}
	for _, opts := range []Options{
		{MaxDocumentBytes: 10}, {MaxSourceBytes: 10}, {Resources: ResourcePolicy{MaxNodes: 1}}, {Resources: ResourcePolicy{MaxRelations: 1}},
	} {
		g, err := NewBatch("rev", opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = g.addDocumentsSync(context.Background(), documents(source, "main.go", "a/a.go", "b/b.go")...); !errors.Is(err, ErrBuildBudget) {
			t.Fatalf("opts=%+v err=%v", opts, err)
		}
		if len(g.Result().Nodes()) != 0 {
			t.Fatal("budget published data")
		}
	}
}

func TestMethodsClosuresAndGenericCalls(t *testing.T) {
	source := fstest.MapFS{"source.go": {Data: []byte(`package p
// +spec=` + "`generic type`" + `
type Box[T any] struct{}
// +rule=` + "`method rule`" + `
func (b *Box[T]) Run(){ Work[int]() }
func Work[T any](){}
func Entry(){ callback:=func(){ Work[int]() }; callback() }
`)}}
	g, r, err := Analyze(context.Background(), "rev", documents(source, "source.go"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Gaps()) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", r.Gaps())
	}
	rows := query(t, g, `MATCH (n:Method {qualifiedName:'Box.Run'}) RETURN n`, nil)
	if len(rows) != 1 || len(rows[0]["n"].(Node).Markers) != 1 {
		t.Fatal(rows)
	}
	if len(query(t, g, `MATCH (:Method {name:'Run'})-[:calls]->(:Function {name:'Work'}) RETURN 1`, nil)) != 1 {
		t.Fatal("generic call unresolved")
	}
	rows = query(t, g, `MATCH (:Function {name:'Entry'})-[:calls]->(n) RETURN n`, nil)
	if len(rows) != 1 || rows[0]["n"].(Node).Name != "func" {
		t.Fatalf("Entry should call only its closure, got %v", rows)
	}
	calls := g.RelationsFrom(rows[0]["n"].(Node).ID, Calls)
	if len(calls) != 1 {
		t.Fatalf("expected one call in the closure, got %v", calls)
	}
	if target, ok := g.Node(calls[0].Target); !ok || target.Name != "Work" {
		t.Fatalf("closure should call Work, got %+v", target)
	}
}

// +case=Two sibling function literals and a nested literal own distinct call sites even when their names coincide.
func TestGoClosureCallSites(t *testing.T) {
	source := fstest.MapFS{"app.go": {Data: []byte(`package app
func inspect() {}
func withCallback(f func()) { f() }
func run() {
	inspect()
	withCallback(func() { inspect(); withCallback(func() { inspect() }) })
	withCallback(func() { inspect() })
}`)}}
	g, report, err := Analyze(context.Background(), "rev", documents(source, "app.go"), Options{Admission: AnalysisAdmission()})
	if err != nil {
		t.Fatal(err)
	}
	target := g.Find("app.go", Function, "inspect")
	if len(target) != 1 {
		t.Fatal(target)
	}
	// Each expected source is anchored at its declaration name or func keyword.
	want := map[[2]int][2]int{
		{5, 2}: {4, 6}, {6, 24}: {6, 15}, {6, 57}: {6, 48}, {7, 24}: {7, 15},
	}
	for _, edge := range g.RelationsTo(target[0].ID, Calls) {
		site := [2]int{edge.Location.Line, edge.Location.Column}
		caller, ok := g.Node(edge.Source)
		anchor, expected := want[site]
		if !ok || !expected || caller.Kind != Function || caller.NameLocation == nil ||
			[2]int{caller.NameLocation.Line, caller.NameLocation.Column} != anchor {
			t.Fatalf("unexpected caller at %v: %+v", site, caller)
		}
		delete(want, site)
	}
	if len(want) != 0 {
		t.Fatalf("missing calls %v; diagnostics %+v", want, report.Gaps())
	}
}

func TestConsumerAccessors(t *testing.T) {
	source := fstest.MapFS{"main.go": {Data: []byte(`package p
type Box struct{}
func (b Box) Run() { Work(); Work() }
func Work() {}
`)}}
	g, report, err := Analyze(context.Background(), "rev", documents(source, "main.go"), Options{})
	if err != nil || len(report.Gaps()) != 0 {
		t.Fatal(report, err)
	}
	methods := g.Find("main.go", Method, "Box.Run")
	if len(methods) != 1 || methods[0].Location.EndLine != 3 || methods[0].Location.EndColumn == 0 {
		t.Fatal(methods)
	}
	if got := g.Find("main.go", Function, "Work"); len(got) != 1 || got[0].Location.Line != 4 {
		t.Fatal(got)
	}
	node, ok := g.Node(methods[0].ID)
	if !ok || !reflect.DeepEqual(node, methods[0]) {
		t.Fatal(node, methods[0], ok)
	}
	edges := g.RelationsFrom(methods[0].ID, Calls)
	if len(edges) != 2 {
		t.Fatal(edges)
	}
	target, ok := g.Node(edges[0].Target)
	if !ok || target.QualifiedName != "Work" {
		t.Fatal(target, ok)
	}
	if len(g.RelationsTo(target.ID, Calls)) != 2 {
		t.Fatal(g.RelationsTo(target.ID, Calls))
	}
	if len(g.Find("main.go", Interface, "Box.Run")) != 0 {
		t.Fatal("kind filter ignored")
	}
}

func TestEvidenceDetachedAcrossAccessAndQuery(t *testing.T) {
	ctx := context.Background()
	loc := Location{Path: "a.go", Line: 1, Column: 1}
	nodes := map[string]Node{"a": {ID: "a", Kind: Function, Name: "entry", Location: &loc}, "b": {ID: "b", Kind: Function, Name: "target", Location: &loc}}
	relations := map[string]Relation{"r": {ID: "r", Source: "a", Target: "b", Kind: Calls, Confidence: Exact, Evidence: []Evidence{{Basis: "call", Confidence: Exact}}, Location: loc}}
	g := newGraphFixture("proofs", nodes, relations, analysis.GraphReport{Snapshot: "proofs"}, graphstore.Limits{Rows: 100, Bytes: 1 << 20, Hops: 8}, time.Second)
	var err error
	var original Relation
	for _, r := range g.Relations() {
		if r.Kind == Calls {
			original = r
			break
		}
	}
	// Supporting evidence is optional; inject one to exercise pointer ownership.
	proofLocation := original.Location
	original.Evidence[0].Location = &proofLocation
	g.relations[original.ID] = fixtureEdge(original)
	g.store, err = g.materialize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(r Relation) { r.Evidence[0].Basis = "mutated"; r.Evidence[0].Location.Path = "mutated" }
	for _, get := range []func() []Relation{g.Relations, func() []Relation { return g.RelationsFrom(original.Source) }, func() []Relation { return g.RelationsTo(original.Target) }} {
		for _, r := range get() {
			if r.ID == original.ID {
				mutate(r)
			}
		}
	}
	rows, err := g.Query(ctx, "MATCH ()-[r:calls]->() RETURN r", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		r := row["r"].(Relation)
		if r.ID == original.ID {
			mutate(r)
		}
	}
	rows, err = g.Query(ctx, "MATCH p=()-[:calls*1..1]->() RETURN p", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		for _, r := range row["p"].(Path).Relations {
			if r.ID == original.ID {
				mutate(r)
			}
		}
	}
	if !reflect.DeepEqual(g.relations[original.ID].Relation(original.ID), original) {
		t.Fatal("evidence alias escaped")
	}
	rows, err = g.Query(ctx, "MATCH ()-[r:calls]->() RETURN r.evidenceData AS evidence", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		var proof []Evidence
		if err := json.Unmarshal([]byte(row["evidence"].(string)), &proof); err != nil || len(proof) == 0 {
			t.Fatal(row, err)
		}
	}
}

// Typed navigation never needs the query index. A canceled first query must
// leave index construction retryable for later, concurrent readers.
func TestSnapshotLazyQueryIndex(t *testing.T) {
	g := newGraphFixture("lazy", map[string]Node{"a": {ID: "a", Kind: Function, Name: "A", QualifiedName: "A", Location: &Location{Path: "a.go"}}}, nil, analysis.GraphReport{Snapshot: "lazy"}, graphstore.Limits{Rows: 10, Bytes: 1 << 20, Hops: 8}, time.Second)
	if len(g.Nodes()) != 1 || len(g.Find("a.go", Function, "A")) != 1 || g.store != nil {
		t.Fatal("typed navigation allocated query storage")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.Query(ctx, "MATCH (n) RETURN n", nil); !errors.Is(err, context.Canceled) || g.store != nil {
		t.Fatal("canceled query published an index", err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			rows, err := g.Query(context.Background(), "MATCH (n:Function) RETURN n", nil)
			if err != nil || len(rows) != 1 {
				t.Errorf("concurrent first query: %v %v", rows, err)
			}
		})
	}
	wg.Wait()
	if g.store == nil {
		t.Fatal("successful query did not retain its index")
	}
}

func fixtureEdge(r Relation) *emission.Edge {
	r = cloneRelation(r)
	return &emission.Edge{Source: r.Source, Target: r.Target, Kind: r.Kind, Confidence: r.Confidence, Evidence: r.Evidence, Location: &r.Location}
}

func newGraphFixture(snapshot string, nodes map[string]Node, relations map[string]Relation, report analysis.GraphReport, limits graphstore.Limits, timeout time.Duration) *Graph {
	edges := emission.EdgeTable{}
	for id, r := range relations {
		edges[id] = fixtureEdge(r)
	}
	g, err := newGraph(context.Background(), snapshot, Options{MaxResultRows: limits.Rows, MaxResultBytes: limits.Bytes, MaxQueryHops: limits.Hops, QueryTimeout: timeout}, emission.Output{Nodes: nodes, Relations: edges}, report)
	if err != nil {
		panic(err)
	}
	return g
}

// +case=Enumeration, both adjacency directions and Cypher expose the same physical edge with independent evidence.
// +link=component://docs/resource.md#关系存储
func TestPlacementViews(t *testing.T) {
	g := built(t, Options{})
	all := g.Relations()
	if len(all) != g.Report().Relations || len(all) != len(g.relations)+len(g.parents) {
		t.Fatal("publication count disagrees with graph")
	}
	for _, r := range all {
		if r.Kind != LocatedIn || g.nodes[r.Target].Kind != DocumentNodeKind {
			continue
		}
		if r.ID != (identity.ContainmentKey{Child: r.Source, Parent: r.Target}).ID() || len(r.Evidence) != 1 || r.Evidence[0].Basis != "declaration_location" {
			t.Fatalf("invalid placement: %+v", r)
		}
		out := g.RelationsFrom(r.Source, LocatedIn)
		if len(out) != 1 || !reflect.DeepEqual(out[0], r) {
			t.Fatal(out)
		}
		out[0].Evidence[0].Basis = "changed"
		found := false
		for _, in := range g.RelationsTo(r.Target, LocatedIn, Calls) {
			if reflect.DeepEqual(in, r) {
				found = true
			}
		}
		if !found {
			t.Fatal("incoming placement missing")
		}
		rows := query(t, g, "MATCH ()-[r:located_in]->() WHERE r.id = $id RETURN r", map[string]any{"id": r.ID})
		if len(rows) != 1 || !reflect.DeepEqual(rows[0]["r"], r) {
			t.Fatal(rows)
		}
		rows[0]["r"].(Relation).Evidence[0].Basis = "changed"
		if !reflect.DeepEqual(g.RelationsFrom(r.Source, LocatedIn), []Relation{r}) {
			t.Fatal("placement evidence escaped")
		}
		return
	}
	t.Fatal("no symbol placement")
}
