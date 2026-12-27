package python

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tamnd/gopy/ast"
	"github.com/tamnd/gopy/parser"
	"github.com/tamnd/gopy/symtable"
)

// +case=Nested scopes follow the SDK block owners. If symtable rejects an
// unmatched nonlocal, the compiler AST still preserves navigable declarations.
func TestCompilerScopes(t *testing.T) {
	const source = "def outer():\n    x = 1\n    def inner():\n        nonlocal x\n        return x\n"
	f := Facts{Language: "python", Path: "code.py", Source: []byte(source), LineStarts: []int{0, 13, 23, 40, 59}}
	mod, _ := parser.ParseString(source, f.Path, parser.ModeFile)
	blocks := compileScopes(f, mod)
	fn := mod.(*ast.Module).Body[0].(*ast.FunctionDef)
	outer, inner := blocks[fn], blocks[fn.Body[1]]
	if outer == nil || inner == nil || outer.GetScope("x") != symtable.Cell || inner.GetScope("x") != symtable.Free {
		t.Fatalf("incomplete closure: %v", blocks)
	}
	f.Source = []byte("def inner():\n    nonlocal x\n    return x\n")
	f.LineStarts = []int{0, 13, 28}
	mod, _ = parser.ParseString(string(f.Source), f.Path, parser.ModeFile)
	if compileScopes(f, mod) != nil {
		t.Fatal("expected rejected symbol table")
	}
	got, err := Extract(t.Context(), f, time.Second)
	if err != nil || len(got.Declarations) != 1 || got.Declarations[0].Name != "inner" {
		t.Fatal(got.Declarations, err)
	}
	if _, err = Extract(t.Context(), f, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

// +case=CRLF, UTF-8, a continued string and nested suites all use
// original source bytes. Neither comments nor the next sibling leak in.
// +link=component://docs/frontend/README.md#语法事实与语言规则
func TestPythonSDKPositions(t *testing.T) {
	const inner = "def job():\n        return '好'"
	const first = "def run():\n    note = 'abc\\\nxyz'\n    " + inner + "  # comment\n    return job()"
	const second = "async def next_job(): pass"
	// +case=An empty line after an inline suite must not erase the
	// method span or extend it into a sibling declaration.
	const stub = "async def fetch(self): ..."
	const ready = "def ready(self): pass"
	const api = "class Service:\n    " + stub + "\n\n    " + ready
	for _, newline := range []string{"\n", "\r\n"} {
		raw := func(s string) string { return strings.ReplaceAll(s, "\n", newline) }
		source := raw("\ufeff# 标记\n" + first + " # end\n\n" + api + "\n\n" + second + ";")
		f := Facts{Path: "api.py", Language: "python", Source: []byte(source), LineStarts: []int{0}}
		for i, c := range source {
			if c == '\n' {
				f.LineStarts = append(f.LineStarts, i+1)
			}
		}
		got, err := Extract(t.Context(), f, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"run": raw(first), "run.job": raw(inner), "next_job": raw(second),
			"Service": raw(api), "Service.fetch": stub, "Service.ready": ready}
		for _, d := range got.Declarations {
			if expected, ok := want[d.QualifiedName]; ok {
				if text := source[d.Start:d.End]; text != expected {
					t.Errorf("%q %s: %q, want %q", newline, d.QualifiedName, text, expected)
				}
				delete(want, d.QualifiedName)
			}
		}
		if len(want) > 0 {
			t.Fatal(want)
		}
		if len(got.Calls) != 1 || source[got.Calls[0].Start:got.Calls[0].End] != "job()" {
			t.Fatal(got.Calls)
		}
	}
}

// +case=An inherited literal start changes with the token. Parentheses
// keep their own source range, including around adjacent strings.
// +link=component://docs/frontend/README.md#语法事实与语言规则
func TestPythonLiteralCalls(t *testing.T) {
	for _, expr := range []string{`'好'.join(items)`, `'ab' 'cd'.format(items)`, `("abc").format(items)`, `("abc".format)(items)`} {
		source := "# heading\r\ndef report(items):\r\n    return " + expr + "\r\n"
		got, err := Extract(t.Context(), Facts{Path: "report.py", Language: "python", Source: []byte(source)}, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Calls) != 1 || source[got.Calls[0].Start:got.Calls[0].End] != expr {
			t.Fatalf("want %q, got %+v", expr, got.Calls)
		}
	}
}

// +case=A multiline token can supply both the opening and closing offsets
// of a docstring in a file with a BOM and CRLF line endings.
// +link=component://docs/frontend/python.md
func TestMultilineDocstringOffsets(t *testing.T) {
	const doc = "r\"\"\"first\r\n    末行\"\"\""
	source := "\ufeffclass Note:\r\n    " + doc + "\r\n"
	f := extractPython(t, source)
	got := f.Declarations[0].Documentation
	if len(got) != 1 || got[0].Text != doc || source[got[0].Start:got[0].End] != doc {
		t.Fatalf("docstring: %+v", got)
	}
}
