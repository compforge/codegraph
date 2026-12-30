package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

func TestMultilanguageGraph(t *testing.T) {
	for _, tc := range []struct{ path, source, language string }{
		{"app.py", "# +spec=Entry contract\ndef entry():\n    work()\n\ndef work():\n    pass\n", "python"},
		{"app.js", "// +spec=Entry contract\nfunction entry(){ work() }\nfunction work(){}", "javascript"},
		{"app.ts", "// +spec=Entry contract\nfunction entry(): void { work() }\nfunction work(): void {}", "typescript"},
		{"app.tsx", "// +spec=Entry contract\nfunction entry(){ work() }\nfunction work(){}", "tsx"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			g, r, err := Analyze(context.Background(), "rev", []Document{{Path: tc.path, Content: []byte(tc.source)}}, Options{})
			if err != nil || len(r.Gaps()) != 0 {
				t.Fatal(r, err)
			}
			rows := query(t, g, `MATCH (a:Function {name:'entry'})-[r:calls]->(b:Function {name:'work'}) RETURN a,r,b`, nil)
			if len(rows) != 1 {
				t.Fatal(rows)
			}
			a := rows[0]["a"].(pkg.Node)
			edge := rows[0]["r"].(pkg.Relation)
			if a.Language != tc.language || edge.Confidence != pkg.Exact || len(a.Markers) != 1 || a.Markers[0].Text != "Entry contract" {
				t.Fatal(rows)
			}
			if len(query(t, g, `MATCH (:Symbol) RETURN 1`, nil)) != 0 {
				t.Fatal("generic Symbol kind leaked")
			}
		})
	}
}

// +case=Unsupported files leave declarations from admitted SDK files intact.
// +link=component://docs/frontend/README.md
func TestUnsupportedLanguageAlongsideGo(t *testing.T) {
	for _, path := range []string{"Main.java", "main.rs", "main.c", "main.cpp", "main.rb", "Makefile", "unknown.cgtest"} {
		t.Run(path, func(t *testing.T) {
			g, r, err := Analyze(context.Background(), "rev", []Document{{Path: path, Content: []byte("class Unexpected {}")}, {Path: "ok.go", Content: []byte("package p\nfunc Work() {}")}}, Options{})
			if err != nil || !hasDiagnostic(r, "unsupported_language") {
				t.Fatal(r, err)
			}
			found := false
			for _, n := range g.Nodes() {
				if n.Name == "Unexpected" {
					t.Fatal(n)
				}
				if n.Name == "Work" && n.Kind == pkg.Function {
					found = true
				}
			}
			if !found {
				t.Fatal(g.Nodes())
			}
		})
	}
}
func TestModuleImportExpansion(t *testing.T) {
	for _, tc := range []struct{ entry, target, source, dependency string }{
		{"src/app.ts", "src/lib.ts", "import {work} from './lib'; export function entry() {}", "export function work() {}"},
		{"pkg/app.py", "pkg/lib.py", "from .lib import work\ndef entry():\n    pass\n", "def work():\n    pass\n"},
	} {
		t.Run(tc.entry, func(t *testing.T) {
			fs := fstest.MapFS{tc.entry: {Data: []byte(tc.source)}, tc.target: {Data: []byte(tc.dependency)}}
			g, r, err := buildTestBuilder(context.Background(), "rev", documents(fs, tc.entry), Options{})
			if err != nil || !hasDiagnostic(r, "unresolved_import") {
				t.Fatal(r, err)
			}
			r, err = g.addDocumentsSync(context.Background(), documents(fs, tc.target)...)
			if err != nil || len(r.Gaps()) != 0 {
				t.Fatal(r, err)
			}
			q := `MATCH (a:Document)-[r:imports]->(b:Module)<-[:declares]-(:Document {path:$path}) RETURN a,r,b`
			rows := query(t, g.Result(), q, map[string]any{"path": tc.target})
			if len(rows) != 1 || rows[0]["r"].(pkg.Relation).Confidence != pkg.Exact {
				t.Fatal(rows)
			}
			g2, r, err := Analyze(context.Background(), "rev", documents(fs, tc.entry, tc.target), Options{})
			if err != nil || len(r.Gaps()) != 0 || !reflect.DeepEqual(g.Result().Nodes(), g2.Nodes()) || !reflect.DeepEqual(g.Result().Relations(), g2.Relations()) {
				t.Fatal(r, err)
			}
		})
	}
}

func TestModuleUncertainty(t *testing.T) {
	for _, tc := range []struct{ path, source string }{
		{"app.py", "def work():\n    pass\ndef entry(work):\n    work()\n"},
		{"app.js", "function work(){} function entry(work){work()}"},
		{"app.ts", "function work(){} function entry(work: () => void){work()}"},
		{"app.py", "def work():\n    pass\ndef entry():\n    obj.work()\n"},
		{"app.py", "def work():\n    pass\ndef entry():\n    return lambda: work()\n"},
		{"app.js", "function work(){} function entry(){return work => work()}"},
		{"app.ts", "function work(){} function entry(){return function(work: () => void){work()}}"},
	} {
		g, r, err := Analyze(context.Background(), "rev", []Document{{Path: tc.path, Content: []byte(tc.source)}}, Options{})
		if err != nil || (len(r.Gaps()) == 0) || !hasDiagnostic(r, "dynamic_call") {
			t.Fatal(r, err)
		}
		if len(query(t, g, `MATCH ()-[:calls]->() RETURN 1`, nil)) != 0 {
			t.Fatal("shadowed or receiver call became an edge", g.Relations())
		}
	}
}

func TestMixedLanguageIsolationAndRollback(t *testing.T) {
	fs := fstest.MapFS{"a.go": {Data: []byte("package p; func Work(){}; func Entry(){Work()}")}, "a.py": {Data: []byte("def Work():\n    pass\ndef Entry():\n    Work()\n")}}
	g, r, err := buildTestBuilder(context.Background(), "rev", documents(fs, "a.go", "a.py"), Options{})
	if err != nil || len(r.Gaps()) != 0 {
		t.Fatal(r, err)
	}
	for _, row := range query(t, g.Result(), `MATCH (a)-[:calls]->(b) RETURN a,b`, nil) {
		if row["a"].(pkg.Node).Language != row["b"].(pkg.Node).Language {
			t.Fatal("cross-language name binding", row)
		}
	}
	before := g.Result().Nodes()
	fs["a.py"].Data = []byte("def Changed():\n    pass\n")
	if _, err = g.addDocumentsSync(context.Background(), documents(fs, "a.py")...); !errors.Is(err, ErrSnapshotChanged) || !reflect.DeepEqual(before, g.Result().Nodes()) {
		t.Fatal(err)
	}
	g, err = NewBatch("rev", Options{Resources: ResourcePolicy{MaxNodes: 2}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g.addDocumentsSync(context.Background(), documents(fs, "a.go", "a.py")...); !errors.Is(err, ErrBuildBudget) || len(g.Result().Nodes()) != 0 {
		t.Fatal("non-Go bypassed atomic budget", err)
	}
}

func TestModuleDeclarationsAndMarkers(t *testing.T) {
	for _, tc := range []struct {
		path, source string
		want         map[string]pkg.NodeKind
		marked       string
	}{
		{"app.py", "# +spec=Class contract\nclass Box:\n    # +rule=Method contract\n    def run(self):\n        pass\n", map[string]pkg.NodeKind{"Box": pkg.Class, "Box.run": pkg.Method}, "Box.run"},
		{"app.ts", "// +rule=Export contract\nexport class Box { run() {} }\ninterface Reader {}\ntype Alias = string;\nconst work = () => {};\nenum Mode { On, Off }", map[string]pkg.NodeKind{"Box": pkg.Class, "Box.run": pkg.Method, "Reader": pkg.Interface, "Alias": pkg.TypeAlias, "work": pkg.Variable, "Mode": pkg.Enum, "Mode.On": pkg.Constant, "Mode.Off": pkg.Constant}, "Box"},
		{"app.js", "// +rule=Export contract\nexport function entry() {}", map[string]pkg.NodeKind{"entry": pkg.Function}, "entry"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			g, r, err := Analyze(context.Background(), "rev", []Document{{Path: tc.path, Content: []byte(tc.source)}}, Options{})
			if err != nil || len(r.Gaps()) != 0 {
				t.Fatal(r, err)
			}
			got := map[string]pkg.NodeKind{}
			for _, n := range g.Nodes() {
				if n.Kind != pkg.DocumentNodeKind && !n.Kind.IsOccurrence() && n.Kind != pkg.Import && n.Kind != pkg.Export && n.Location != nil {
					got[n.QualifiedName] = n.Kind
				}
				if n.QualifiedName == tc.marked && (len(n.Markers) != 1 || n.Markers[0].Kind != pkg.Rule) {
					t.Fatal("marker ownership", n)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatal(got, tc.want)
			}
			if tc.marked == "Box.run" && len(query(t, g, `MATCH (:Class)-[:contains]->(:Method {name:'run'}) RETURN 1`, nil)) != 1 {
				t.Fatal("method containment lost")
			}
		})
	}
}

func TestImportCandidatesAndScope(t *testing.T) {
	fs := fstest.MapFS{
		"src/app.ts": {Data: []byte("import './lib';")},
		"src/lib.ts": {Data: []byte("export function run(){}")},
		"src/lib.js": {Data: []byte("export function run(){}")},
	}
	g, r, err := Analyze(context.Background(), "rev", documents(fs, "src/app.ts", "src/lib.ts", "src/lib.js"), Options{})
	if err != nil || len(r.Gaps()) != 0 {
		t.Fatal(r, err)
	}
	rows := query(t, g, `MATCH (:Document)-[r:imports]->() RETURN r`, nil)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for _, row := range rows {
		if row["r"].(pkg.Relation).Confidence != pkg.Constrained {
			t.Fatal(row)
		}
	}
	g, r, err = Analyze(context.Background(), "rev", documents(fs, "src/app.ts", "src/lib.ts", "src/lib.js"), Options{Scope: []string{"src/app.ts"}})
	if err != nil || (len(r.Gaps()) == 0) || len(g.Nodes()) != 5 || !hasDiagnostic(r, "out_of_scope") {
		t.Fatal(r, err)
	}
}

func TestUnsupportedAndMalformedLanguages(t *testing.T) {
	for _, tc := range []struct{ path, source, code string }{
		{"data.json", "{\"x\":1}", "unsupported_language"},
		{"bad.py", "def :\n", "parse_error"},
		{"bad.ts", "function {", "parse_error"},
		{"unknown.cg-unrecognized", "text", "unsupported_language"},
		{"app.js", "import(target)", "dynamic_import"},
	} {
		_, r, err := Analyze(context.Background(), "rev", []Document{{Path: tc.path, Content: []byte(tc.source)}}, Options{})
		if err != nil || (len(r.Gaps()) == 0) || !hasDiagnostic(r, tc.code) {
			t.Fatal(tc.path, r, err)
		}
	}
}

func TestLanguageDiscoveryAndCapabilities(t *testing.T) {
	for path, want := range map[string]string{"a.pyi": "python", "a.mts": "typescript", "a.cts": "typescript", "a.jsx": "javascript", "a.mjs": "javascript", "a.cjs": "javascript", "a.rs": "", "a.cpp": ""} {
		if got := Language(path); got != want {
			t.Fatalf("%s: %s != %s", path, got, want)
		}
	}
	if len(Capabilities("missing-language")) != 0 {
		t.Fatal("unknown language capability invented")
	}
	for _, cap := range Capabilities() {
		if cap.Language == "gomod" || cap.Language == "json" || cap.Language == "toml" {
			if len(cap.Declarations) != 0 || len(cap.Limitations) == 0 {
				t.Fatal(cap)
			}
			continue
		}
		relations := []pkg.RelationKind{pkg.OccursIn, pkg.BindsTo, pkg.Aliases, pkg.Declares, pkg.Contains, pkg.Encloses, pkg.Imports, pkg.Uses, pkg.Calls, pkg.Reads, pkg.Writes, pkg.UsesType, pkg.Captures, pkg.Extends}
		if cap.Language == "python" {
			relations = append([]pkg.RelationKind{pkg.OccursIn, pkg.BindsTo, pkg.Aliases, pkg.Decorates}, relations[3:]...)
		} else if cap.Language != "go" {
			relations = append([]pkg.RelationKind{pkg.OccursIn, pkg.BindsTo, pkg.Aliases, pkg.Exports, pkg.Decorates}, relations[3:]...)
		}
		if cap.Language == "go" || cap.Language == "typescript" || cap.Language == "tsx" {
			relations = append(relations, pkg.Implements)
		}
		if cap.Language == "typescript" || cap.Language == "tsx" {
			relations = append(relations, pkg.Overrides)
		}
		relations = append([]pkg.RelationKind{pkg.InNamespace}, relations...)
		if len(cap.Declarations) == 0 || !reflect.DeepEqual(cap.Relations, relations) || len(cap.Markers) != 5 {
			t.Fatal(cap)
		}
	}
	if cap := Capabilities("rust"); len(cap) != 0 {
		t.Fatal(cap)
	}
}

func TestMultilanguageExpansionBudget(t *testing.T) {
	fs := fstest.MapFS{"a.js": {Data: []byte("import './b.js';")}, "b.js": {Data: []byte("import './c.js';")}, "c.js": {Data: []byte("function work(){}")}}
	for _, opts := range []Options{{MaxDocuments: 2}, {Resources: ResourcePolicy{MaxRelations: 1}}} {
		g, err := NewBatch("rev", opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = g.addDocumentsSync(context.Background(), documents(fs, "a.js", "b.js", "c.js")...); !errors.Is(err, ErrBuildBudget) || len(g.Result().Nodes()) != 0 {
			t.Fatal("import budget did not roll back", err)
		}
	}
}

// +case=Partial Compilation rebinds SDK facts when a missing peer arrives at either analysis level.
// +link=component://docs/compiler/README.md#局部编译
func TestSDKPartialCompilation(t *testing.T) {
	for _, tc := range []struct{ language, entry, source, peer, definition string }{
		{"go", "entry.go", "package p\nfunc Entry(){Work()}", "model.go", "package p\nfunc Work(){}"},
		{"python", "entry.py", "from model import Work\ndef Entry(): Work()", "model.py", "def Work(): pass"},
		{"typescript", "entry.tsx", "import {Work} from './model'; export function Entry(){Work()}", "model.ts", "export function Work(){}"},
	} {
		t.Run(tc.language, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				b, err := NewBatch("partial", Options{Level: level})
				if err != nil {
					t.Fatal(err)
				}
				for i, doc := range []Document{{Path: tc.entry, Content: []byte(tc.source)}, {Path: tc.peer, Content: []byte(tc.definition)}} {
					f, err := b.Extract(t.Context(), doc)
					if err != nil {
						t.Fatal(err)
					}
					if err := b.Add(f); err != nil {
						t.Fatal(err)
					}
					g, report, err := b.Analyze(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					entry := g.Find(tc.entry, pkg.Function, "Entry")
					if len(entry) != 1 {
						t.Fatalf("%v missing caller: %+v", level, report.Gaps())
					}
					calls := g.RelationsFrom(entry[0].ID, pkg.Calls)
					if len(calls) != i {
						t.Fatalf("%v expected %d calls, got %+v with %+v", level, i, calls, report.Gaps())
					}
					if i == 1 {
						target, ok := g.Node(calls[0].Target)
						if !ok || target.Name != "Work" || target.Location == nil || target.Location.Path != tc.peer {
							t.Fatalf("%v wrong target: %+v", level, target)
						}
					}
				}
			}
		})
	}
}
