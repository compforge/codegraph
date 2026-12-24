package python

import (
	"strings"
	"testing"
	"time"

	"github.com/tamnd/gopy/parser"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

func extractPython(t *testing.T, source string) Facts {
	t.Helper()
	f := Facts{Language: "python", Path: "sample.py", Source: []byte(source), LineStarts: []int{0}}
	for i, c := range source {
		if c == '\n' {
			f.LineStarts = append(f.LineStarts, i+1)
		}
	}
	got, err := Extract(t.Context(), f, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestPythonContextLimitKeepsFileFacts(t *testing.T) {
	for _, prefix := range []string{strings.Repeat("x = 1\n", 4000), "x = " + strings.Repeat("not ", 70) + "flag\n"} {
		f := extractPython(t, prefix+"import tail\ndef last(): return tail.run()\n")
		if len(f.Issues) != 1 || f.Issues[0].Code != "context_limit" || len(f.Statements) >= 4000 {
			t.Fatal(len(f.Statements), f.Issues)
		}
		if len(f.Imports) != 1 || f.Imports[0].Path != "tail" || len(f.Declarations) != 2 || f.Declarations[1].Name != "last" || len(f.Calls) != 1 {
			t.Fatal(f.Imports, f.Declarations, f.Calls)
		}
	}
}

func TestPythonDefaultEvaluationOrder(t *testing.T) {
	f := extractPython(t, "def make():\n    return lambda a, b=one(), /, c=two(), *args, d, e=three(), **kw: later()\n")
	params := f.Statements[0].Body[0].Value.Children[0].Children
	if len(params) != 7 || params[0].Text != "a" || params[1].Children[0].Text != "b" || params[2].Children[0].Text != "c" || params[4].Text != "d" || params[5].Children[0].Text != "e" {
		t.Fatal(params)
	}
	var names []string
	for _, a := range f.StructuredFlow[1].Actions {
		if read, ok := a.(ir.FlowAccess); ok && read.Kind == ir.LoadName {
			names = append(names, read.Variable.Name)
		}
	}
	if strings.Join(names, ",") != "one,two,three" || len(f.Calls) != 4 || !f.Calls[3].Blocked {
		t.Fatal(names, f.Calls)
	}
}

func TestPythonComprehensionEvaluationScopes(t *testing.T) {
	const src = "def make(xs):\n    return [x for x in (lambda: xs)() for y in more(x) if check(y)]\n"
	f := extractPython(t, src)
	e := f.Statements[0].Body[0].Value
	if e.Kind != "comprehension" || len(e.Children) != 3 || len(e.Children[1].Children) != 3 {
		t.Fatal(e)
	}
	outer := f.Lexical.ScopeAt(e.Children[0].Children[1].Span)
	inner := f.Lexical.ScopeAt(e.Children[1].Children[1].Span)
	body := strings.LastIndex(src, "xs)")
	lambda := f.Lexical.ScopeAt(Span{Start: body, End: body + 2})
	if outer == inner || f.Lexical.Scopes[lambda].Parent != outer || f.Lexical.Scopes[inner].Parent != outer {
		t.Fatal(f.Lexical.Scopes)
	}
}

func TestPythonPatternPairs(t *testing.T) {
	const source = "def f(obj):\n    match obj:\n        case {'x': Point(y=found), **rest}:\n            return found, rest\n"
	f := extractPython(t, source)
	for _, name := range []string{"found", "rest"} {
		start := strings.LastIndex(source, name)
		b := f.Lexical.Lookup(name, Span{Start: start, End: start + len(name)})
		if len(b) != 1 || b[0].NameSite.Start != strings.Index(source, name) {
			t.Errorf("%s: %v", name, b)
		}
	}
}

func TestPythonNestedPatternOwners(t *testing.T) {
	const src = "def f(obj):\n    match obj:\n        case Box(_, child=Box(value=run), value=other):\n            return run, other\n"
	f := extractPython(t, src)
	for _, name := range []string{"run", "other", "value", "child", "_"} {
		start := strings.LastIndex(src, name)
		got := f.Lexical.Lookup(name, Span{Start: start, End: start + len(name)})
		want := 0
		if name == "run" || name == "other" {
			want = 1
		}
		if len(got) != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestPythonMatchParseErrors(t *testing.T) {
	for _, src := range []string{"match x:\n    case {'bad':}: pass\n", "# match\ndef missing(:\n", "match = )\n"} {
		_, want := parser.ParseString(src, "bad.py", parser.ModeFile)
		_, got := parseModule(src, "bad.py")
		if got == nil || want == nil || got.Error() != want.Error() {
			t.Errorf("%q: got %v, want %v", src, got, want)
		}
	}
}

func TestPythonNamedExpressionWrites(t *testing.T) {
	const src = "def entry(a, b):\n    x = a\n    (x := b)\n    [(x := v) for v in b]\n    return x\n"
	f := extractPython(t, src)
	site := func(prefix string) Span {
		start := strings.Index(src, prefix)
		return Span{Start: start, End: start + 1}
	}
	first, second, third := site("x = a"), site("x := b"), site("x := v")
	got := f.Lexical.Lookup("x", third)
	if len(got) != 1 || got[0].NameSite != first {
		t.Fatal(got)
	}
	if f.Values.WriteSources[first] != site("a\n") || f.Values.WriteSources[second] != site("b)\n    [") {
		t.Fatal(f.Values.WriteSources)
	}
	var writes []Span
	for _, r := range f.References {
		if r.Name == "x" && r.Kind == pkg.Writes {
			writes = append(writes, r.Span)
		}
	}
	if len(writes) != 2 || writes[0] != second || writes[1] != third {
		t.Fatal(writes)
	}
	for _, action := range f.StructuredFlow[1].Actions {
		if kill, ok := action.(ir.FlowInvalidation); ok && kill.Barrier == ir.InvalidateWrites {
			for _, v := range kill.Writes {
				if v.Name == "x" {
					return
				}
			}
		}
	}
	t.Fatal("missing outer x invalidation", f.StructuredFlow)
}
