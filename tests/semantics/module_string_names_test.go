package semantics_test

import (
	"reflect"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Quoted names survive both import and forwarding. Only a star
// clause can expose an unrelated export from the same module.
// +link=component://docs/compiler/analysis.md#模块导出表
func TestModuleStringNames(t *testing.T) {
	const src = `function run(){} export {run as "*",run as "other",run as ""}; export function Extra(){}`
	for _, tc := range []struct{ name, route, clause, want string }{
		{"direct", "", `{"*" as Work}`, "run"},
		{"named", `export {"*" as Work} from "./lib"`, "{Work}", "run"},
		{"hidden", `export {"*" as Work} from "./lib"`, "{Extra as Work}", ""},
		{"other", `export {"other" as Work} from "./lib"`, "{Work}", "run"},
		{"other hidden", `export {"other" as Work} from "./lib"`, "{Extra as Work}", ""},
		{"wildcard", `export * from "./lib"`, "{Extra as Work}", "Extra"},
		{"wildcard missing", `export * from "./lib"`, "{Work}", ""},
		{"star via wildcard", `export * from "./lib"`, `{"*" as Work}`, "run"},
		{"empty direct", "", `{"" as Work}`, "run"},
		{"empty from", `export {"" as Work} from "./lib"`, "{Work}", "run"},
		{"empty to", `export {"*" as ""} from "./lib"`, `{"" as Work}`, "run"},
		{"empty hidden", `export {"" as Work} from "./lib"`, "{Extra as Work}", ""},
		{"empty via wildcard", `export * from "./lib"`, `{"" as Work}`, "run"},
	} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			for _, ext := range []string{".ts", ".tsx", ".js"} {
				t.Run(tc.name+"/"+string(level)+ext, func(t *testing.T) {
					lib := cg.Document{Path: "pkg/lib" + ext, Content: []byte(src)}
					spec := "../pkg/lib"
					if tc.route != "" {
						spec = "../pkg/api"
					}
					app := cg.Document{Path: "app/use" + ext, Content: []byte("import " + tc.clause + " from '" + spec + "'; export function Entry(){ Work() }")}
					docs := []cg.Document{app}
					if tc.route != "" {
						docs = append(docs, cg.Document{Path: "pkg/api" + ext, Content: []byte(tc.route)})
					}
					opts := cg.Options{Level: level}
					b, _, err := buildTestBuilder(t.Context(), "names", docs, opts)
					if err != nil {
						t.Fatal(err)
					}
					partial := b.Result()
					for _, r := range partial.Relations() {
						if r.Kind == cg.Calls {
							t.Fatalf("missing module supplied call %+v", r)
						}
					}
					if _, err = addDocumentsSync(b, t.Context(), lib); err != nil {
						t.Fatal(err)
					}
					g := b.Result()
					full, _, err := cg.Analyze(t.Context(), "names", append(docs, lib), opts)
					if err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(full.Nodes(), g.Nodes()) || !reflect.DeepEqual(full.Relations(), g.Relations()) {
						t.Fatal("supplement changed graph")
					}
					count := 0
					for _, r := range g.Relations() {
						if r.Kind != cg.Calls {
							continue
						}
						n, _ := g.Node(r.Target)
						if tc.want == "" || n.Name != tc.want || n.Location.Path != lib.Path || r.Confidence != cg.Exact || r.Location.Path != app.Path {
							t.Fatalf("unexpected target %s %+v", n.Name, r)
						}
						checkDependencyEvidence(t, g, r.ID)
						count++
					}
					if (tc.want != "" && count != 1) || (tc.want == "" && count != 0) {
						t.Fatalf("got %d calls, want %q", count, tc.want)
					}
				})
			}
		}
	}
}

// +case=Python has no default-import syntax.
func TestPythonNamedDefault(t *testing.T) {
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "named", []cg.Document{
			{Path: "pkg/app.py", Content: []byte("from .lib import default as Work\ndef Entry(): Work()\n")},
			{Path: "pkg/lib.py", Content: []byte("def default(): pass\n")},
		}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		var imports, calls int
		for _, n := range g.Nodes() {
			if n.Kind != cg.Import {
				continue
			}
			if b := n.Binding; b == nil || b.ImportedName != "default" || b.LocalName != "Work" || b.Form != "named" {
				t.Errorf("%s unexpected import %+v", level, b)
			}
			imports++
		}
		for _, r := range g.Relations() {
			if r.Kind == cg.Calls {
				n, _ := g.Node(r.Target)
				if n.Name != "default" || n.Location.Path != "pkg/lib.py" || r.Confidence != cg.Exact {
					t.Fatalf("%s unexpected call %+v", level, r)
				}
				calls++
			}
		}
		if imports != 1 || calls != 1 {
			t.Errorf("%s got %d imports, %d calls", level, imports, calls)
		}
	}
}
