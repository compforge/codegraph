package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=A comprehension may shadow an import in its enclosing function, but its first iterable still uses the enclosing environment.
// +link=component://docs/compiler/README.md
func TestPythonComprehensionScopes(t *testing.T) {
	for _, tc := range []struct {
		name, body, target string
	}{
		{"pattern capture", "match payload:\n        case {'id': value, **run}:\n            return run()", ""},
		{"before capture", "run()\n    match payload:\n        case {'id': value, **run}:\n            pass", ""},
		{"unrelated capture", "match payload:\n        case {'id': value, **rest}:\n            return run()", "run"},
		{"walrus", "[(run := local) for item in [1]]\n    return run()", "local"},
		{"before assignment", "run()\n    [(run := local) for item in [1]]", ""},
		{"nested", "[[(run := local) for y in xs] for xs in [[1]]]\n    return run()", "local"},
		{"set", "{(run := local) for item in [1]}\n    return run()", "local"},
		{"dict", "{item: (run := local) for item in [1]}\n    return run()", "local"},
		{"rhs shadowed", "[(run := local) for local in [other]]\n    return run()", ""},
		{"iteration target", "[run for run in []]\n    return run()", "run"},
		{"first iterable", "return [run() for run in run()]", "run"},
		{"later iterable", "return [item for run in [] for item in run()]", ""},
		{"lazy", "gen = ((run := local) for item in [1])\n    return run()", ""},
		{"unknown", "[(run := item) for item in []]\n    return run()", ""},
		{"reassigned", "[(run := local) for item in [1]]\n    run = other\n    return run()", ""},
		{"lambda boundary", "[(lambda: (run := local)) for item in [1]]\n    return run()", "run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "from other import run\ndef local(): return 42\ndef entry():\n    " + tc.body + "\n"
			g, _, err := cg.Analyze(t.Context(), "scopes", []cg.Document{
				{Path: "entry.py", Content: []byte(source)},
				{Path: "other.py", Content: []byte("def run(): return []\n")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (:Function {name:'entry'})-[r:calls]->(target:Function) RETURN target.name AS name, r`, nil)
			if tc.target == "" && len(rows) == 0 {
				return
			}
			if tc.target == "" || len(rows) != 1 || rows[0]["name"] != tc.target {
				t.Fatalf("want calls to %q, got %v", tc.target, rows)
			}
			call := rows[0]["r"].(cg.Relation)
			if call.Location.StartByte != strings.LastIndex(source, "run()") {
				t.Fatalf("wrong call site: %+v", call.Location)
			}
			if tc.target == "local" && call.Confidence != cg.Constrained {
				t.Fatal(rows)
			}
		})
	}
}

// +case=Function-scoped var shadows even before the block, while a block-scoped declaration does not escape.
func TestECMAScriptVariableScopes(t *testing.T) {
	for _, ext := range []string{"js", "ts", "tsx"} {
		source := `import { run } from './other';
function hoisted() { run(); { var run = unknown; } }
function loop() { for (var run of items) {} run(); }
function block() { { let run = unknown; run(); } run(); }
function nested() { function child() { var run = unknown; } run(); }
function staticBlocks() { class Example { static { var run = unknown; } } run(); }`
		g, _, err := cg.Analyze(t.Context(), "scopes", []cg.Document{
			{Path: "entry." + ext, Content: []byte(source)},
			{Path: "other." + ext, Content: []byte("export function run() {}")},
		}, cg.Options{})
		if err != nil {
			t.Fatal(err)
		}
		rows := query(t, g, `MATCH (caller:Function)-[:calls]->(:Function {name:'run'}) RETURN caller.name AS name`, nil)
		got := map[string]bool{}
		for _, r := range rows {
			got[r["name"].(string)] = true
		}
		if len(rows) != 3 || !got["block"] || !got["nested"] || !got["staticBlocks"] {
			t.Errorf("%s: %v", ext, rows)
		}
	}
}

// +case=The binding at a call site wins over a same-named module function, even when the callable came from an import.
func TestPythonNamedExpressionShadowsModuleFunction(t *testing.T) {
	const source = `from other import work
def run(): return 0
def entry():
    [(run := work) for item in [1]]
    return run()
`
	g, _, err := cg.Analyze(t.Context(), "shadow", []cg.Document{
		{Path: "entry.py", Content: []byte(source)},
		{Path: "other.py", Content: []byte("def work(): return 42\n")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'entry'})-[:calls]->(target:Function) RETURN target.name AS name`, nil)
	if len(rows) != 1 || rows[0]["name"] != "work" {
		t.Fatal(rows)
	}
}

// +case=An arrow function keeps its own declaration identity when it shadows a top-level function.
func TestTypeScriptLocalCallableIdentity(t *testing.T) {
	const source = "function work(){} function entry(){const work=()=>{}; work()}"
	g, _, err := cg.Analyze(t.Context(), "scope", []cg.Document{{Path: "app.ts", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'entry'})-[r:calls]->() RETURN r`, nil)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	edge := rows[0]["r"].(cg.Relation)
	target, ok := g.Node(edge.Target)
	if !ok || edge.Confidence != cg.Exact || target.QualifiedName != "entry.work" || target.Location == nil || target.Location.StartByte != strings.Index(source, "work=") {
		t.Fatalf("expected the local arrow, got %+v via %+v", target, edge)
	}
}

// +case=A single spelling can supply the parameter type, the function value and a typeof operand without mixing their targets.
// +link=component://docs/compiler/README.md
func TestTypeScriptLexicalSpaces(t *testing.T) {
	const source = `interface load { title:string }
class Item { save(){} }
function fetch():Item {return new Item()}
const load = fetch
function run(arg:load){load().save(); return arg.title}
type Action = typeof load`
	g, _, err := cg.Analyze(t.Context(), "meanings", []cg.Document{{Path: "app.ts", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]cg.RelationKind{"fetch": cg.Calls, "Item.save": cg.Calls, "load.title": cg.Reads}
	var types, values int
	for _, r := range g.Relations() {
		if r.Location.Line < 5 {
			continue
		}
		n, _ := g.Node(r.Target)
		if want[n.QualifiedName] == r.Kind {
			delete(want, n.QualifiedName)
		}
		if n.Name != "load" {
			continue
		}
		switch r.Kind {
		case cg.UsesType:
			if n.Kind != cg.Interface || r.Location.Line != 5 {
				t.Errorf("wrong type: %+v", n)
			}
			types++
		case cg.Reads:
			if n.Kind != cg.Variable {
				t.Errorf("wrong value: %+v", n)
			}
			values++
		}
	}
	if types != 1 || values != 2 || len(want) > 0 {
		t.Fatalf("type uses=%d value reads=%d missing=%v", types, values, want)
	}
}
