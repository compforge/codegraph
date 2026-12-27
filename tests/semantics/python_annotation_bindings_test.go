package semantics_test

import (
	"context"
	"slices"
	"testing"

	"github.com/compforge/codegraph"
)

// +case:id=python-signature-bindings,expect=`Parameter names bind in the body; annotations and defaults retain enclosing-scope references`
func TestPythonSignatureReferences(t *testing.T) {
	cases := []struct {
		name, source string
		want         int
	}{
		{"annotation and body", "def use(value: Model):\n    return Model\n", 2},
		{"typed default", "def use(value: Model = Model):\n    return Model\n", 3},
		{"generic union and return", "def use(value: list[Model] | Model) -> Model:\n    return Model\n", 4},
		{"splat annotations", "def use(*args: Model, **kwargs: Model):\n    return Model\n", 3},
		{"own parameter", "def use(Model: Model = Model) -> Model:\n    return Model\n", 3},
		{"body assignment", "def use(value: Model = Model) -> Model:\n    Model = value\n    return Model\n", 3},
		{"bare shadow", "def use(Model):\n    return Model\n", 0},
		{"splat shadow", "def use(*Model):\n    return Model\n", 0},
		{"keyword splat shadow", "def use(**Model):\n    return Model\n", 0},
		{"outer parameter", "def outer(Model):\n    def inner(value: Model = Model) -> Model:\n        return Model\n", 0},
		{"outer annotation", "def outer(value: Model):\n    def inner(other: Model) -> Model:\n        return Model\n", 4},
		{"nested own shadow", "def outer():\n    def inner(Model: Model = Model) -> Model:\n        return Model\n", 3},
		{"lambda default", "use = lambda Model=Model: Model\n", 1},
		{"nested lambda default", "def use(value=lambda Model: Model):\n    return Model\n", 1},
		{"unrelated signature", "def other(Model: Model):\n    return Model\ndef use(value: Model):\n    return Model\n", 3},
		{"quoted annotation", "def use(value: 'Model'):\n    return Model\n", 1},
	}
	for _, imported := range []bool{false, true} {
		for _, tc := range cases {
			name := tc.name
			if imported {
				name = "import/" + name
			}
			t.Run(name, func(t *testing.T) {
				prelude := "class Model: pass\n"
				docs := []codegraph.Document{}
				confidence := codegraph.Exact
				if imported {
					prelude = "from pkg.models import Model\n"
					confidence = codegraph.Constrained
					docs = append(docs, codegraph.Document{Path: "pkg/models.py", Content: []byte("class Model: pass\n")})
				}
				docs = append(docs, codegraph.Document{Path: "pkg/app.py", Content: []byte(prelude + tc.source)})
				g, _, err := codegraph.Build(context.Background(), "signature", docs, codegraph.Options{})
				if err != nil {
					t.Fatal(err)
				}
				rows := query(t, g, `MATCH (source)-[r:reads|uses_type|calls]->(:Class {name:'Model'}) WHERE source.kind <> 'Reference' RETURN r`, nil)
				if len(rows) != tc.want {
					t.Fatalf("references=%d want=%d rows=%v diagnostics=%v", len(rows), tc.want, rows, g.Report().Diagnostics)
				}
				for _, row := range rows {
					if row["r"].(codegraph.Relation).Confidence != confidence {
						t.Fatal(row)
					}
				}
			})
		}
	}
}

func TestPythonParameterBindingFacts(t *testing.T) {
	source := []byte("def use(a, b: Model, c=Model, d: Model=Model, /, *args: Model, e: Model=Model, **kwargs: Model) -> Model:\n    return a, b, c, d, args, e, kwargs\n")
	g, err := codegraph.NewBuilder("facts", codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	facts, err := g.Extract(context.Background(), codegraph.Document{Path: "app.py", Content: source})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, ref := range facts.References {
		counts[ref.Name]++
	}
	if counts["Model"] != 9 {
		t.Fatal(counts)
	}
	for _, name := range []string{"a", "b", "c", "d", "args", "e", "kwargs"} {
		if counts[name] != 1 {
			t.Fatalf("parameter binding emitted as read: %s count=%d", name, counts[name])
		}
	}
}

func TestPythonDefaultCallsAndBodyShadowing(t *testing.T) {
	for _, source := range []string{
		"def use(target=target()):\n    target()\n",
		"def use(value=target()):\n    target = value\n    target()\n",
		"use = lambda target=target(): target()\n",
	} {
		g, _, err := codegraph.Build(context.Background(), "defaults", []codegraph.Document{
			{Path: "pkg/lib.py", Content: []byte("def target(): pass\n")},
			{Path: "pkg/app.py", Content: []byte("from pkg.lib import target\n" + source)},
		}, codegraph.Options{})
		if err != nil {
			t.Fatal(err)
		}
		rows := query(t, g, `MATCH ()-[r:calls]->(:Function {name:'target'}) RETURN r`, nil)
		if len(rows) != 1 || rows[0]["r"].(codegraph.Relation).Confidence != codegraph.Constrained {
			t.Fatalf("source=%s calls=%v diagnostics=%v", source, rows, g.Report().Diagnostics)
		}
	}
}

// +case=An annotated receiver binds at the signature, including imported aliases; absent external classes do not borrow same-named local methods.
func TestPythonAnnotatedReceiverCalls(t *testing.T) {
	const local = "class Clock:\n    def tick(self): pass\nclass Gauge:\n    def tick(self): pass\n"
	for _, tc := range []struct{ name, source, target string }{
		{"local", "def poll(c: Clock):\n    c.tick()", "app.py:Clock.tick"},
		{"other local", "def poll(c: Gauge):\n    c.tick()", "app.py:Gauge.tick"},
		{"default", "def poll(c: Clock = None):\n    c.tick()", "app.py:Clock.tick"},
		{"imported alias", "from clocks import Clock as Timer\ndef poll(c: Timer):\n    c.tick()", "clocks.py:Clock.tick"},
		{"multiple imports", "import missing as unused, clocks as lib\ndef poll(c: lib.Clock):\n    c.tick()", "clocks.py:Clock.tick"},
		{"same-name external import", "from external import Clock\ndef poll(c: Clock):\n    c.tick()", ""},
		{"namespace import", "import clocks as lib\ndef poll(c: lib.Clock):\n    c.tick()", "clocks.py:Clock.tick"},
		{"external namespace", "import external as lib\ndef poll(c: lib.Clock):\n    c.tick()", ""},
		{"external alias", "from external import Clock as Timer\ndef poll(c: Timer):\n    c.tick()", ""},
		{"body import", "def poll(c: Clock):\n    from external import Clock\n    c.tick()", "app.py:Clock.tick"},
		{"non-null branch", "def poll(c: Clock | None):\n    if c is not None: c.tick()", "app.py:Clock.tick"},
		{"reversed guard", "import clocks as lib\ndef poll(c: None | lib.Clock):\n    if None is c: return\n    c.tick()", "clocks.py:Clock.tick"},
		{"nullable shadow", "def poll(Clock: Clock | None):\n    if Clock is not None: Clock.tick()", "app.py:Clock.tick"},
		{"parameter shadows class", "def poll(Clock: Clock):\n    Clock.tick()", "app.py:Clock.tick"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docs := []codegraph.Document{
				{Path: "app.py", Content: []byte(local + tc.source + "\n")},
				{Path: "clocks.py", Content: []byte("class Clock:\n    def tick(self): pass\n")},
				{Path: ".venv/lib/site-packages/external.py", Content: []byte("class Clock:\n    def tick(self): pass\n")},
			}
			g, report, err := codegraph.Build(context.Background(), "annotations", docs, codegraph.Options{Admission: codegraph.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			rows := query(t, g, `MATCH (:Function {name:'poll'})-[r:calls]->(target:Method {name:'tick'}) RETURN target,r`, nil)
			if tc.target == "" {
				if len(rows) != 0 || !hasDiagnostic(report, "dynamic_call") {
					t.Fatalf("expected an unresolved call; rows=%v diagnostics=%v", rows, report.Diagnostics)
				}
				return
			}
			if len(rows) != 1 {
				t.Fatalf("want only %s, got %v", tc.target, rows)
			}
			target := rows[0]["target"].(codegraph.Node)
			if target.Location.Path+":"+target.QualifiedName != tc.target || rows[0]["r"].(codegraph.Relation).Confidence != codegraph.Constrained {
				t.Fatalf("want constrained %s, got %v", tc.target, rows)
			}
		})
	}
}

// +case=The result belongs to the callee's scope. Async, generator and
// decorated calls do not necessarily return the annotated instance.
// +link=component://docs/frontend/python.md#模块与导入
func TestPythonResultAnnotations(t *testing.T) {
	const factory = `import lib.model as lib
def make() -> lib.Clock:
    return lib.Clock()

async def later() -> lib.Clock:
    return lib.Clock()

def items() -> lib.Clock:
    yield lib.Clock()

@wrap
def wrapped() -> lib.Clock:
    return lib.Clock()

def maybe() -> lib.Clock | None:
    return None
`
	const app = `import factory
from factory import make as create
from lib.model import Clock as Timer, Other as Clock

def run(unknown):
    current = create()
    saved = current
    current = unknown
    saved.tick()
    current.tick()
    direct = factory.make()
    direct.tick()
    pending = factory.later()
    pending.tick()
    iterator = factory.items()
    iterator.tick()
    decorated = factory.wrapped()
    decorated.tick()
    optional = factory.maybe()
    optional.tick()

def uncertain(item: Timer | None, either: Timer | Clock | None):
    item.tick()
    if item is None:
        item.tick()
    if item != None:
        item.tick()
    if either is not None:
        either.tick()

def overwritten(item: Timer | None, replacement):
    item = replacement
    if item is not None:
        item.tick()
`
	const model = "class Clock:\n    def tick(self): pass\nclass Other:\n    def tick(self): pass\n"
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		g, _, err := codegraph.Build(t.Context(), "result", []codegraph.Document{
			{Path: "app.py", Content: []byte(app)},
			{Path: "factory.py", Content: []byte(factory)},
			{Path: "lib/model.py", Content: []byte(model)},
		}, codegraph.Options{Level: level, Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		var calls []string
		for _, r := range g.Relations() {
			if r.Kind != codegraph.Calls || r.Location.Path != "app.py" {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.Name != "tick" {
				continue
			}
			if n.Location.Path != "lib/model.py" || n.QualifiedName != "Clock.tick" || r.Confidence != codegraph.Constrained {
				t.Fatalf("%s: %+v -> %+v", level, r, n)
			}
			calls = append(calls, app[r.Location.StartByte:r.Location.EndByte])
			checkDependencyEvidence(t, g, r.ID)
		}
		slices.Sort(calls)
		if !slices.Equal(calls, []string{"direct.tick()", "saved.tick()"}) {
			t.Fatalf("%s got %v", level, calls)
		}
	}
}

// +case=A rebound parameter cannot provide constrained evidence for the incoming class.
func TestPythonReassignedReceiver(t *testing.T) {
	source := "class Clock:\n    def tick(self): pass\ndef poll(c: Clock, unknown):\n    c = unknown\n    c.tick()\n"
	g, _, err := codegraph.Build(context.Background(), "rebound", []codegraph.Document{{Path: "app.py", Content: []byte(source)}}, codegraph.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rows := query(t, g, `MATCH (:Function {name:'poll'})-[r:calls]->(:Method {name:'tick'}) RETURN r`, nil)
	if len(rows) != 1 || rows[0]["r"].(codegraph.Relation).Confidence != codegraph.Speculative {
		t.Fatal(rows)
	}
}

// +case=Resolving an import does not establish the receiver of an unrelated dynamic call.
// +link=component://AGENTS.md#从源码到图
func TestPythonPartialKnowledge(t *testing.T) {
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		for _, annotation := range []string{"", ": Clock"} {
			docs := []codegraph.Document{
				{Path: "app.py", Content: []byte("from clocks import Clock\ndef poll(c" + annotation + "):\n    c.tick()\n")},
				{Path: "clocks.py", Content: []byte("class Clock:\n    def tick(self): pass\n")},
			}
			g, report, err := codegraph.Build(t.Context(), "partial", docs, codegraph.Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			files := query(t, g, `MATCH (:Document {path:'app.py'})-[r:depends_on]->(:Document {path:'clocks.py'}) RETURN r`, nil)
			methods := query(t, g, `MATCH (:Function {name:'poll'})-[r]->(:Method {name:'tick'}) WHERE r.uses = true RETURN r`, nil)
			if len(files) != 1 {
				t.Fatalf("%s %q lost import dependency: %v", level, annotation, report.Diagnostics)
			}
			if annotation == "" {
				if len(methods) != 0 || !hasDiagnostic(report, "dynamic_call") {
					t.Fatalf("%s invented a target or lost the gap: %v %v", level, methods, report.Diagnostics)
				}
				continue
			}
			if len(methods) != 1 {
				t.Fatalf("%s missing call: %v %v", level, methods, report.Diagnostics)
			}
			r := methods[0]["r"].(codegraph.Relation)
			if r.Kind != codegraph.Calls || r.Confidence != codegraph.Constrained {
				t.Fatal(r)
			}
		}
	}
}

// +case=Definition-site annotations and values reaching a method call
// rebind against the current snapshot at both analysis levels.
// +link=component://docs/frontend/python.md#模块与导入
func TestPythonSDKPartialCompilation(t *testing.T) {
	const source = `import lib.service as sdk
def run(item: sdk.Client, unknown):
    sdk = unknown
    item.send()

def create(unknown):
    current = sdk.Client()
    saved = current
    current = unknown
    saved.send()
    current.send()
`
	const model = "class Client:\n    def send(self): pass\n"
	for _, level := range []codegraph.AnalysisLevel{codegraph.O1, codegraph.O2} {
		b, err := codegraph.NewBuilder("python", codegraph.Options{Level: level, Admission: codegraph.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		for _, doc := range []codegraph.Document{
			{Path: "app/run.py", Content: []byte(source)},
			{Path: "other/service.py", Content: []byte(model)},
			{Path: "lib/service.py", Content: []byte(model)},
		} {
			f, err := b.Extract(t.Context(), doc)
			if err != nil {
				t.Fatal(err)
			}
			if err = b.Add(f); err != nil {
				t.Fatal(err)
			}
			g, _, err := b.Build(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			var lines []int
			for _, r := range g.Relations() {
				if r.Kind != codegraph.Calls || r.Location.Path != "app/run.py" {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.Name != "send" {
					continue
				}
				if n.Location.Path != "lib/service.py" || n.QualifiedName != "Client.send" || r.Confidence != codegraph.Constrained {
					t.Fatalf("%s: %+v -> %+v", level, r, n)
				}
				lines = append(lines, r.Location.Line)
				checkDependencyEvidence(t, g, r.ID)
			}
			slices.Sort(lines)
			var want []int
			if doc.Path == "lib/service.py" {
				want = []int{4, 10}
			}
			if !slices.Equal(lines, want) {
				t.Fatalf("%s after %s: got send calls on %v, want %v", level, doc.Path, lines, want)
			}
		}
	}
}
