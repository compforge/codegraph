package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Every Python import item has a source identity. Only the last store to a name in one statement supplies its local and exported value.
// +link=component://docs/compiler.md
func TestPythonImportStores(t *testing.T) {
	for _, tc := range []struct{ stmt, local, want string }{
		{"from lib import run, run", "run", "run"},
		{"from lib import run as x, run as x", "x", "run"},
		{"from lib import (run as x, keep, other as x)", "x", "other"},
		{"from lib import other as x, run as x", "x", "run"},
	} {
		t.Run(tc.stmt, func(t *testing.T) {
			src := tc.stmt + "\ndef local(): return " + tc.local + "()\n"
			docs := []cg.Document{
				{Path: "lib.py", Content: []byte("def run(): pass\ndef keep(): pass\ndef other(): pass\n")},
				{Path: "bridge.py", Content: []byte(src)},
				{Path: "app.py", Content: []byte("from bridge import " + tc.local + "\ndef caller(): return " + tc.local + "()\n")},
			}
			for _, policy := range []*cg.AdmissionPolicy{nil, cg.AnalysisAdmission()} {
				g, _, err := cg.Build(t.Context(), "imports", docs, cg.Options{Admission: policy})
				if err != nil {
					t.Fatal(err)
				}
				for _, caller := range []string{"local", "caller"} {
					rows := query(t, g, "MATCH (:Function {name:$name})-[:calls]->(target:Function) RETURN target.name AS target", map[string]any{"name": caller})
					if len(rows) != 1 || rows[0]["target"] != tc.want {
						t.Errorf("%s calls %v, want only %s", caller, rows, tc.want)
					}
				}
				if policy != nil {
					continue
				}
				var ids []string
				var last string
				for _, n := range g.Nodes() {
					if n.Kind != cg.Import || n.Location.Path != "bridge.py" || n.Name != tc.local {
						continue
					}
					ids = append(ids, n.ID)
					if n.NameLocation != nil && n.NameLocation.StartByte == strings.LastIndex(tc.stmt, tc.local) {
						last = n.ID
					}
					if len(g.RelationsFrom(n.ID, cg.Aliases)) != 1 {
						t.Errorf("lost source alias for %+v", n)
					}
				}
				if len(ids) != 2 || last == "" {
					t.Fatalf("expected two addressable import items in %s, got %v", tc.stmt, ids)
				}
				for _, pattern := range []string{"(:CallSite {path:'bridge.py'})-[:binds_to]->(i:Import)", "(:Import {path:'app.py'})-[:aliases]->(i:Import)"} {
					rows := query(t, g, "MATCH "+pattern+" RETURN i.id AS id", nil)
					if len(rows) != 1 || rows[0]["id"] != last {
						t.Errorf("%s: %v, want last item %s", pattern, rows, last)
					}
				}
			}
		})
	}
}

// +case=An unresolved final import hides the earlier target in local and downstream lookups.
func TestPythonUnresolvedFinalImport(t *testing.T) {
	g, _, err := cg.Build(t.Context(), "imports", []cg.Document{
		{Path: "lib.py", Content: []byte("def run(): pass\n")},
		{Path: "bridge.py", Content: []byte("from lib import run as x, missing as x\ndef local(): return x()\n")},
		{Path: "app.py", Content: []byte("from bridge import x\ndef caller(): return x()\n")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, edge := range g.Relations() {
		if edge.Kind == cg.Calls {
			t.Errorf("earlier import leaked: %+v", edge)
		}
	}
}

// +case=Only names written by the same statement are ordered. Alternative imports on separate branches stay unresolved.
func TestPythonImportStatementBoundary(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"same statement", "import first as lib, second as lib", "second.py"},
		{"different branches", "if flag:\n        import first as lib\n    else:\n        import second as lib", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _, err := cg.Build(t.Context(), "imports", []cg.Document{
				{Path: "app.py", Content: []byte("def choose(flag):\n    " + tc.body + "\n    return lib.run()\n")},
				{Path: "first.py", Content: []byte("def run(): pass\n")},
				{Path: "second.py", Content: []byte("def run(): pass\n")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, "MATCH (:Function {name:'choose'})-[:calls]->(target:Function) RETURN target.path AS path", nil)
			if tc.want == "" && len(rows) == 0 {
				return
			}
			if len(rows) != 1 || rows[0]["path"] != tc.want {
				t.Fatalf("lib.run() targets %v, want %q", rows, tc.want)
			}
		})
	}
}
