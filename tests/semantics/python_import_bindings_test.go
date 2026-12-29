package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Every Python import item has a source identity. The final definite store supplies the local and exported value.
// +link=component://docs/compiler/README.md
func TestPythonImportStores(t *testing.T) {
	for _, tc := range []struct{ stmt, local, want string }{
		{"from lib import run, run", "run", "run"},
		{"from lib import run as x, run as x", "x", "run"},
		{"from lib import (run as x, keep, other as x)", "x", "other"},
		{"from lib import other as x, run as x", "x", "run"},
		{"from lib import run as x\nfrom lib import other as x", "x", "other"},
		{"from lib import other as x; from lib import run as x", "x", "run"},
	} {
		t.Run(tc.stmt, func(t *testing.T) {
			src := tc.stmt + "\ndef local(): return " + tc.local + "()\n"
			docs := []cg.Document{
				{Path: "lib.py", Content: []byte("def run(): pass\ndef keep(): pass\ndef other(): pass\n")},
				{Path: "bridge.py", Content: []byte(src)},
				{Path: "app.py", Content: []byte("from bridge import " + tc.local + "\ndef caller(): return " + tc.local + "()\n")},
			}
			for _, policy := range []*cg.AdmissionPolicy{nil, cg.AnalysisAdmission()} {
				g, _, err := cg.Analyze(t.Context(), "imports", docs, cg.Options{Admission: policy})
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
	for _, separator := range []string{", ", "\nfrom lib import "} {
		g, _, err := cg.Analyze(t.Context(), "imports", []cg.Document{
			{Path: "lib.py", Content: []byte("def run(): pass\n")},
			{Path: "bridge.py", Content: []byte("from lib import run as x" + separator + "missing as x\ndef local(): return x()\n")},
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
}

// +case=Bindings inside a branch, loop or handler cannot unconditionally overwrite earlier imports.
func TestPythonImportStatementBoundary(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"same statement", "import first as lib, second as lib", "second.py"},
		{"conditional", "import first as lib\n    if flag:\n        import second as lib", "first.py,second.py"},
		{"loop", "import first as lib\n    for _ in flag:\n        import second as lib", "first.py,second.py"},
		{"handler", "try:\n        import first as lib\n    except ImportError:\n        import second as lib", "first.py,second.py"},
		{"mixed stores", "import first as lib\n    lib = flag\n    import second as lib", "second.py"},
		{"different branches", "if flag:\n        import first as lib\n    else:\n        import second as lib", "first.py,second.py"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _, err := cg.Analyze(t.Context(), "imports", []cg.Document{
				{Path: "app.py", Content: []byte("def choose(flag):\n    " + tc.body + "\n    return lib.run()\n")},
				{Path: "first.py", Content: []byte("def run(): pass\n")},
				{Path: "second.py", Content: []byte("def run(): pass\n")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, "MATCH (:Function {name:'choose'})-[:calls]->(target:Function) RETURN target.path AS path", nil)
			var paths []string
			for _, row := range rows {
				paths = append(paths, row["path"].(string))
			}
			slices.Sort(paths)
			if strings.Join(paths, ",") != tc.want {
				t.Fatalf("lib.run() targets %v, want %q", paths, tc.want)
			}
		})
	}
}

// +case=Each use sees the import that reaches it.
// +link=component://docs/compiler/README.md
func TestPythonReachingImports(t *testing.T) {
	for _, tc := range []struct{ name, first, second, call string }{
		{"named", "from first import run as x", "from second import run as x", "x()"},
		{"namespace", "import first as x", "import second as x", "x.run()"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "def local():\n    " + tc.first + "\n    " + tc.call + "\n    " + tc.second + "\n    " + tc.call + "\n"
			g, _, err := cg.Analyze(t.Context(), "flow", []cg.Document{
				{Path: "app.py", Content: []byte(src)},
				{Path: "first.py", Content: []byte("def run(): pass\n")},
				{Path: "second.py", Content: []byte("def run(): pass\n")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]string{3: "first.py", 5: "second.py"}
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls {
					continue
				}
				target, _ := g.Node(edge.Target)
				if target.Location.Path != want[edge.Location.Line] {
					t.Errorf("line %d calls %s, want %s", edge.Location.Line, target.Location.Path, want[edge.Location.Line])
				}
				delete(want, edge.Location.Line)
			}
			if len(want) > 0 {
				t.Errorf("missing calls %v", want)
			}
		})
	}
}

// +case=Before a function's first import, the local name is unbound and shadows the outer name.
// +case=The definition position of a nested function does not determine when it reads its enclosing scope.
// +link=component://docs/compiler/README.md
func TestPythonImportExecutionOrder(t *testing.T) {
	for _, tc := range []struct{ name, source, want string }{
		{"before local import", "from lib import outer as x\ndef local():\n    x()\n    from lib import first as x\n", ""},
		{"late global", "def local(): return x()\nfrom lib import first as x\n", "first"},
		{"deferred", "def local():\n    from lib import first as x\n    def deferred(): return x()\n    from lib import second as x\n    return deferred\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _, err := cg.Analyze(t.Context(), "flow", []cg.Document{
				{Path: "app.py", Content: []byte(tc.source)},
				{Path: "lib.py", Content: []byte("def outer(): pass\ndef first(): pass\ndef second(): pass\n")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, "MATCH (:Function)-[:calls]->(target:Function) RETURN target.name AS target", nil)
			if tc.want == "" && len(rows) == 0 {
				return
			}
			if len(rows) != 1 || rows[0]["target"] != tc.want {
				t.Fatalf("calls %v, want %q", rows, tc.want)
			}
		})
	}
}
