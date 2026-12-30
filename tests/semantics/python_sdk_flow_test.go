package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Only the default runs at lambda creation. An ordinary local must
// not take ownership of the call or break its file and directory proofs.
func TestPythonSDKDefaultOwner(t *testing.T) {
	const src = `from lib.jobs import run
def build():
    local = lambda run=run(), *, required: run()
    return local
`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "defaults", []cg.Document{
			{Path: "app/main.py", Content: []byte(src)},
			{Path: "lib/jobs.py", Content: []byte("def run(): pass\n")},
		}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		if vars := g.Find("app/main.py", cg.Variable, "build.local"); len(vars) != 0 {
			t.Fatal(vars)
		}
		job := g.Find("lib/jobs.py", cg.Function, "run")[0]
		calls := g.RelationsTo(job.ID, cg.Calls)
		if len(calls) != 1 {
			t.Fatal(calls)
		}
		call := calls[0]
		owner, _ := g.Node(call.Source)
		if owner.QualifiedName != "build" || call.Confidence != cg.Constrained || call.Location.Line != 3 || src[call.Location.StartByte:call.Location.EndByte] != "run()" {
			t.Fatal(owner, call)
		}
		checkDependencyEvidence(t, g, call.ID)
	}
}

// +case=Defaults run in the enclosing block. A later pattern capture
// shadows the import throughout that block, unlike a parameter in the body.
// +link=component://docs/frontend/python.md#词法绑定与调用
func TestPythonSDKDefaultPatternScope(t *testing.T) {
	const params = "v=load(), /, *, flag=mode(), load=None"
	// The smallest enclosing declaration owns the call. Only def
	// introduces a declaration spanning its own parameter list here.
	for _, form := range []struct{ name, declaration, owner string }{
		{"lambda", "local = lambda " + params + ": load()", "outer"},
		{"def", "def local(" + params + "): return load()", "outer.local"},
	} {
		for _, capture := range []string{"other", "load"} {
			t.Run(form.name+"/"+capture, func(t *testing.T) {
				src := "from lib.jobs import load, mode\ndef outer(obj):\n    " + form.declaration +
					"\n    match obj:\n        case {'shadow': " + capture + "}: pass\n    return local\n"
				for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
					g, _, err := cg.Analyze(t.Context(), "defaults", []cg.Document{
						{Path: "app/main.py", Content: []byte(src)},
						{Path: "lib/jobs.py", Content: []byte("def load(): pass\ndef mode(): pass\n")},
					}, cg.Options{Level: level})
					if err != nil {
						t.Fatal(err)
					}
					owner := g.Find("app/main.py", cg.Function, form.owner)[0]
					for _, name := range []string{"load", "mode"} {
						target := g.Find("lib/jobs.py", cg.Function, name)[0]
						calls := g.RelationsTo(target.ID, cg.Calls)
						if name == capture {
							if len(calls) != 0 {
								t.Fatalf("%v: shadowed import called: %v", level, calls)
							}
							continue
						}
						start := strings.Index(src, name+"()")
						if len(calls) != 1 || calls[0].Source != owner.ID || calls[0].Confidence != cg.Constrained ||
							calls[0].Location.StartByte != start || calls[0].Location.EndByte != start+len(name)+2 {
							t.Fatalf("%v: %s default at %d: %v", level, name, start, calls)
						}
						checkDependencyEvidence(t, g, calls[0].ID)
					}
				}
			})
		}
	}
}

func TestPythonSDKControlBindings(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []int
	}{
		{"with alias", "with run() as run:\n        run()\n    run()", []int{3}},
		{"async with", "async with run() as obj:\n        pass", []int{3}},
		{"async for else", "async for item in items:\n        continue\n    else:\n        run()", []int{6}},
		{"pattern", "match items:\n        case {'run': run}:\n            run()\n    run()", nil},
		{"chain kill", "run = second = items\n    run()", nil},
		{"copies", "first = second = run\n    first()\n    second()", []int{4, 5}},
		{"unpack", "first, second = (run, items)\n    first()\n    second()", []int{4}},
		{"deletes", "del run, items\n    run()", nil},
		{"explicit cause", "raise items from run()", []int{3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				src := "async def entry(items):\n    from lib.jobs import run\n    " + tc.body + "\n"
				g, _, err := cg.Analyze(t.Context(), "control", []cg.Document{
					{Path: "app/main.py", Content: []byte(src)},
					{Path: "lib/jobs.py", Content: []byte("def run(): pass\n")},
				}, cg.Options{Level: level})
				if err != nil {
					t.Fatal(err)
				}
				var lines []int
				for _, call := range g.RelationsTo(g.Find("lib/jobs.py", cg.Function, "run")[0].ID, cg.Calls) {
					lines = append(lines, call.Location.Line)
				}
				if !slices.Equal(lines, tc.want) {
					t.Fatalf("%v: calls %v, want %v", level, lines, tc.want)
				}
			}
		})
	}
}

func TestPythonSDKCapturedBindings(t *testing.T) {
	const source = `def outer(arg):
    with acquire() as resource:
        match arg:
            case {'value': value, **rest}:
                def inner():
                    return arg, resource, value, rest
                return inner
`
	g, _, err := cg.Analyze(t.Context(), "capture", []cg.Document{{Path: "entry.py", Content: []byte(source)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	inner := g.Find("entry.py", cg.Function, "outer.inner")[0]
	var names []string
	for _, edge := range g.RelationsFrom(inner.ID, cg.Captures) {
		n, _ := g.Node(edge.Target)
		if n.NameLocation == nil || source[n.NameLocation.StartByte:n.NameLocation.EndByte] != n.Name {
			t.Fatal(n)
		}
		names = append(names, n.QualifiedName)
	}
	if !slices.Equal(names, []string{"outer.arg", "outer.resource", "outer.value", "outer.rest"}) {
		t.Fatal(names)
	}
}

func TestPythonSDKGuardAndAssignment(t *testing.T) {
	const source = `from lib.models import Item
def entry(x: Item, flag, other):
    x.save()
    x = other
    x.save()
    if flag and isinstance(x, Item):
        x.save()
    if flag or isinstance(x, Item):
        x.save()
`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "conditions", []cg.Document{
			{Path: "app/main.py", Content: []byte(source)},
			{Path: "lib/models.py", Content: []byte("class Item:\n    def save(self): pass\n")},
		}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		var lines []int
		for _, call := range g.RelationsTo(g.Find("lib/models.py", cg.Method, "Item.save")[0].ID, cg.Calls) {
			lines = append(lines, call.Location.Line)
			checkDependencyEvidence(t, g, call.ID)
		}
		if !slices.Equal(lines, []int{3, 7}) {
			t.Fatalf("%v: %v", level, lines)
		}
	}
}

func TestPythonSDKPatternAlternatives(t *testing.T) {
	for _, pattern := range []string{"{'a': 1 | 2, 'b': run}", "{'a': [run] | (run,)}", "Point(value=[run] | (run,))"} {
		t.Run(pattern, func(t *testing.T) {
			src := "from lib.jobs import run\ndef entry(obj):\n    match obj:\n        case " + pattern + ":\n            run()\n            def inner(): return run\n            return inner\n"
			g, _, err := cg.Analyze(t.Context(), "alternatives", []cg.Document{
				{Path: "app/main.py", Content: []byte(src)},
				{Path: "lib/jobs.py", Content: []byte("def run(): pass\n")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			job := g.Find("lib/jobs.py", cg.Function, "run")[0]
			if calls := g.RelationsTo(job.ID, cg.Calls); len(calls) != 0 {
				t.Errorf("shadowed import called: %v", calls)
			}
			inner := g.Find("app/main.py", cg.Function, "entry.inner")[0]
			captures := g.RelationsFrom(inner.ID, cg.Captures)
			vars := g.Find("app/main.py", cg.Variable, "entry.run")
			if len(captures) != 1 || len(vars) != 1 || captures[0].Target != vars[0].ID {
				t.Fatalf("capture %v, storage %v", captures, vars)
			}
		})
	}
}

func TestPythonSDKPatternOperands(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		names   []string
	}{
		{"A(x) | B(x)", []string{"A", "B"}},
		{"{'key': A(x) | B(x) as bound}", []string{"A", "B"}},
		{"(A(x) | B(x))", []string{"A", "B"}},
		{"(A(x) | B(x)) as bound", []string{"A", "B"}},
		{"(A(x) | B(x)) | C(x)", []string{"A", "B", "C"}},
		{"A(x) | (B(x) | C(x))", []string{"A", "B", "C"}},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			src := "from lib.models import A, B, C\ndef entry(obj):\n    match obj:\n        case " + tc.pattern + ":\n            return x\n"
			g, _, err := cg.Analyze(t.Context(), "pattern", []cg.Document{
				{Path: "app/main.py", Content: []byte(src)},
				{Path: "lib/models.py", Content: []byte("class A: pass\nclass B: pass\nclass C: pass\n")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range tc.names {
				model := g.Find("lib/models.py", cg.Class, name)[0]
				reads := g.RelationsTo(model.ID, cg.Reads)
				if len(reads) != 1 || reads[0].Location.Line != 4 || src[reads[0].Location.StartByte:reads[0].Location.EndByte] != name {
					t.Errorf("pattern %s: reads %v", name, reads)
					continue
				}
				checkDependencyEvidence(t, g, reads[0].ID)
			}
		})
	}
}

func TestPythonSDKSharedCell(t *testing.T) {
	for _, body := range []string{
		"x = obj\n    with resource() as x: pass",
		"for x in obj: pass\n    x = obj",
		"match obj:\n        case {'a': x}: pass\n        case {'b': x}: pass",
		"x = obj\n    (x := obj)",
		"(x := obj)\n    x = obj",
		"x = obj\n    [(x := i) for i in obj]",
		"[(x := i) for i in obj]\n    x = obj",
		"x = obj\n    [[(x := i) for i in items] for items in obj]",
		"x = obj\n    gen = ((x := i) for i in obj)",
	} {
		t.Run(body, func(t *testing.T) {
			src := "def entry(obj):\n    " + body + "\n    def inner(): return x\n    return inner\n"
			g, _, err := cg.Analyze(t.Context(), "cell", []cg.Document{{Path: "entry.py", Content: []byte(src)}}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			inner := g.Find("entry.py", cg.Function, "entry.inner")[0]
			captures := g.RelationsFrom(inner.ID, cg.Captures)
			vars := g.Find("entry.py", cg.Variable, "entry.x")
			if len(captures) != 1 || len(vars) != 1 || captures[0].Target != vars[0].ID {
				t.Fatalf("capture %v, storage %v", captures, vars)
			}
		})
	}
}

// +case=Only a write to the same cell invalidates the comprehension alias.
// +link=component://docs/frontend/python.md#词法绑定与调用
func TestPythonSDKNamedValueCell(t *testing.T) {
	const bind = "    [(run := work) for i in [1]]\n"
	for _, tc := range []struct {
		name, body string
		before     bool
		want       int
	}{
		{"untouched", "pass", false, 1},
		{"local", "run = None", false, 1},
		{"attribute", "obj.run = None", false, 1},
		{"write", "nonlocal run\n        run = None", false, 0},
		{"delete", "nonlocal run\n        del run", false, 0},
		{"earlier definition", "nonlocal run\n        run = None", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := "    def clear():\n        " + tc.body + "\n"
			body := bind + inner
			if tc.before {
				body = inner + bind
			}
			src := "from lib.jobs import work\ndef entry(obj):\n" + body + "    clear()\n    return run()\n"
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				g, _, err := cg.Analyze(t.Context(), "cell", []cg.Document{
					{Path: "app/main.py", Content: []byte(src)},
					{Path: "lib/jobs.py", Content: []byte("def work(): pass\n")},
				}, cg.Options{Level: level})
				if err != nil {
					t.Fatal(err)
				}
				work := g.Find("lib/jobs.py", cg.Function, "work")[0]
				calls := g.RelationsTo(work.ID, cg.Calls)
				if len(calls) != tc.want {
					t.Fatalf("%v: calls %v, want %d", level, calls, tc.want)
				}
				for _, call := range calls {
					if call.Confidence != cg.Constrained || src[call.Location.StartByte:call.Location.EndByte] != "run()" {
						t.Fatal(call)
					}
					checkDependencyEvidence(t, g, call.ID)
				}
			}
		})
	}
}

func TestPythonSDKNamedValueOverwritten(t *testing.T) {
	for _, write := range []string{
		"pass",
		"run = obj",
		"(run := obj)",
		"with resource() as run: pass",
		"match obj:\n        case {'fn':run}: pass",
		"[(run := i) for i in obj]",
		"del run",
		"run += obj",
	} {
		t.Run(write, func(t *testing.T) {
			src := "from lib.jobs import work\ndef entry(obj):\n    [(run := work) for i in obj]\n    " + write + "\n    return run()\n"
			g, _, err := cg.Analyze(t.Context(), "overwrite", []cg.Document{
				{Path: "app/main.py", Content: []byte(src)},
				{Path: "lib/jobs.py", Content: []byte("def work(): pass\n")},
			}, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			want := 0
			if write == "pass" {
				want = 1
			}
			if calls := g.RelationsTo(g.Find("lib/jobs.py", cg.Function, "work")[0].ID, cg.Calls); len(calls) != want {
				t.Fatal(calls)
			}
		})
	}
}

// +case=Passing a bound method reads the method without invoking it.
// Only the original instance parameter supplies the implicit receiver.
// +link=component://docs/frontend/python.md#语言能力与限制
func TestPythonBoundMethodReads(t *testing.T) {
	const src = `from lib.base import Base
class Worker(Base):
    def start(worker, submit):
        submit(worker.run)
        submit(target=worker.stop)
    def stop(self): pass
    def changed(self, other):
        self = other
        return self.stop
    @staticmethod
    def detached(self):
        return self.stop
`
	docs := []cg.Document{
		{Path: "app/main.py", Content: []byte(src)},
		{Path: "lib/base.py", Content: []byte("class Base:\n    def run(self): pass\n")},
	}
	g, _, err := cg.Analyze(t.Context(), "callbacks", docs, cg.Options{Admission: cg.AnalysisAdmission()})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]string{strings.Index(src, "run"): "Base.run", strings.Index(src, "stop"): "Worker.stop"}
	for _, edge := range g.Relations() {
		if edge.Location.Path != "app/main.py" || edge.Kind != cg.Reads && edge.Kind != cg.Calls {
			continue
		}
		n, _ := g.Node(edge.Target)
		if n.Kind != cg.Method {
			continue
		}
		if edge.Kind != cg.Reads || edge.Confidence != cg.Constrained || n.QualifiedName != want[edge.Location.StartByte] {
			t.Fatalf("unexpected %s: %+v", n.QualifiedName, edge)
		}
		if n.Name == "run" {
			checkDependencyEvidence(t, g, edge.ID)
		}
		delete(want, edge.Location.StartByte)
	}
	if len(want) > 0 {
		t.Errorf("missing %v", want)
	}
}
