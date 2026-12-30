package semantics_test

import (
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=A runtime guard constrains only paths on which it holds, even without annotations.
// +link=component://docs/compiler/README.md
func TestPythonNarrowing(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		lines      []int
	}{
		{"ternary", "def send(x: str | Event): return x.encode() if isinstance(x, Event) else x", []int{3}},
		{"alias", "def send(x):\n    if isinstance(x, Event):\n        return x.encode()", []int{5}},
		{"qualified", "def send(x):\n    if isinstance(x, lib.Message):\n        x.encode()\n    else:\n        x.encode()\n    x.encode()", []int{5}},
		{"raise", "def send(x):\n    if not isinstance(x, Event):\n        raise ValueError()\n    x.encode()", []int{6}},
		{"elif", "def send(x, flag):\n    if flag: return\n    elif not isinstance(x, Event): return\n    else: x.encode()", []int{6}},
		{"loop guard", "def send(x):\n    while isinstance(x, Event):\n        x.encode()\n        x = None\n    x.encode()", []int{5}},
		{"loop invariant", "def send(x, items):\n    if isinstance(x, Event):\n        for y in items:\n            x.encode()\n        x.encode()", []int{6, 7}},
		{"back edge kills proof", "def send(x, flag):\n    if isinstance(x, Event):\n        while flag:\n            x.encode()\n            x = None", nil},
		{"exit guard", "def send(x):\n    while not isinstance(x, Event):\n        x = None\n    x.encode()", []int{6}},
		{"break bypasses guard", "def send(x):\n    while not isinstance(x, Event):\n        break\n    x.encode()", nil},
		{"loop boundary", "def send(x, items):\n    if isinstance(x, Event):\n        for x in items: pass\n        x.encode()", nil},
		{"shadowed function", "def isinstance(x, cls): return True\ndef send(x):\n    if isinstance(x, Event): x.encode()", nil},
		{"chained assignment", "def send(x):\n    if isinstance(x, Event):\n        y = x = None\n        x.encode()", nil},
		{"guard clause", "def send(x):\n    if not isinstance(x, Event):\n        return\n    x.encode()", []int{6}},
		{"negative", "def send(x):\n    if not isinstance(x, Event):\n        x.encode()\n    else:\n        x.encode()", []int{7}},
		{"reassignment", "def send(x):\n    if isinstance(x, Event):\n        x.encode()\n        x = None\n        x.encode()", []int{5}},
		{"nested", "def send(x, flag):\n    if isinstance(x, Event):\n        if flag:\n            x.encode()\n        x.encode()\n    x.encode()", []int{6, 7}},
		{"join", "def send(x, flag):\n    if isinstance(x, Event):\n        if flag:\n            x = None\n        x.encode()", nil},
		{"closure", "def send(x):\n    if isinstance(x, Event):\n        def later(): return x.encode()\n        return later", nil},
		{"shadowed builtin", "def send(x, isinstance):\n    if isinstance(x, Event): return x.encode()", nil},
		{"shadowed class", "def send(x, Event):\n    if isinstance(x, Event): return x.encode()", nil},
		{"unknown class", "def send(x):\n    if isinstance(x, Missing): return x.encode()", nil},
		{"same spelling in two scopes", "def send(x):\n    if isinstance(x, Event): x.encode()\ndef other(x): x.encode()", []int{4}},
		{"different receiver", "def send(x, y):\n    if isinstance(x, Event): return y.encode()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "from lib import Message as Event\nimport lib\n" + tc.body + "\n"
			for _, opts := range []cg.Options{
				{Level: analysis.O1}, {Level: analysis.O2},
				{Level: analysis.O1, Admission: cg.AnalysisAdmission()},
				{Level: analysis.O2, Admission: cg.AnalysisAdmission()},
			} {
				g, _, err := cg.Analyze(t.Context(), "guards", []cg.Document{
					{Path: "app.py", Content: []byte(src)},
					{Path: "lib.py", Content: []byte("class Message:\n    def encode(self): pass\n")},
					{Path: "other.py", Content: []byte("class Message:\n    def encode(self): pass\n")},
				}, opts)
				if err != nil {
					t.Fatal(err)
				}
				want := map[int]bool{}
				for _, line := range tc.lines {
					want[line] = true
				}
				for _, e := range g.Relations() {
					if e.Kind != cg.Calls {
						continue
					}
					target, _ := g.Node(e.Target)
					if target.Name != "encode" {
						continue
					}
					if target.Location.Path != "lib.py" || !want[e.Location.Line] || e.Confidence != cg.Constrained {
						t.Errorf("level %v: unexpected call at line %d to %s (%s)", opts.Level, e.Location.Line, target.QualifiedName, e.Confidence)
					}
					delete(want, e.Location.Line)
				}
				if len(want) > 0 {
					t.Errorf("level %v: missing calls on lines %v", opts.Level, want)
				}
			}
		})
	}
}

// +case=A handler binds an instance only for an ordinary, uniquely resolved
// exception filter. Reassignment, cleanup and subgroup dispatch exclude it.
// +link=component://docs/compiler/analysis.md#异常控制流
func TestPythonExceptionAlias(t *testing.T) {
	const head = "from errors import Failure as E\nimport errors\n"
	for _, tc := range []struct {
		name, body string
		line       int
	}{
		{"typed", "def use():\n    try: work()\n    except E as err:\n        err.log()\n    err.log()", 6},
		{"qualified", "def use():\n    try: work()\n    except errors.Failure as err:\n        err.log()", 6},
		{"reassigned", "def use(other):\n    try: work()\n    except E as err:\n        err = other\n        err.log()", 0},
		{"shadowed", "def use(E):\n    try: work()\n    except E as err:\n        err.log()", 0},
		{"tuple", "def use():\n    try: work()\n    except (E, ValueError) as err:\n        err.log()", 0},
		{"subgroup", "def use():\n    try: work()\n    except* E as err:\n        err.log()", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				g, _, err := cg.Analyze(t.Context(), "handlers", []cg.Document{
					{Path: "app.py", Content: []byte(head + tc.body + "\n")},
					{Path: "errors.py", Content: []byte("class Failure(Exception):\n    def log(self): pass\n")},
					{Path: "other.py", Content: []byte("class Failure(Exception):\n    def log(self): pass\n")},
				}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, r := range g.Relations() {
					if r.Kind != cg.Calls {
						continue
					}
					n, _ := g.Node(r.Target)
					if n.Name != "log" {
						continue
					}
					if found || r.Location.Line != tc.line || n.Location.Path != "errors.py" || r.Confidence != cg.Constrained {
						t.Fatalf("%s unexpected call %v to %v", level, r, n)
					}
					found = true
				}
				if !found && tc.line != 0 {
					t.Errorf("%s missing handler call at %d", level, tc.line)
				}
			}
		})
	}
}
