package compiler

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/semantic"
)

// +case=Read and exit definitions are available before any import is linked.
// +link=component://docs/compiler.md
func TestReachingDefinitionsBeforeLinking(t *testing.T) {
	const src = "from a import run as x\nif flag:\n    from b import run as x\n    x()\nx()\n"
	c := startProgram(t, map[string]string{"app.py": src, "a.py": "def run(): pass", "b.py": "def run(): pass"})
	x := c.Index
	token := func(start int) semantic.Span { return semantic.Span{Start: start, End: start + 1} }
	first, second := token(strings.Index(src, "x")), token(strings.LastIndex(src, "as x")+3)
	inside, after := token(strings.Index(src, "x()")), token(strings.LastIndex(src, "x()"))
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "control flow":
			if len(c.Flow["app.py"].Blocks) == 0 || len(x.Reaching) != 0 {
				t.Fatal("expected only control flow")
			}
		case "reaching definitions":
			rd := x.Reaching["app.py"]
			if len(c.ExportRules) != 0 || len(x.BoundImports) != 0 || len(c.Names) != 0 {
				t.Fatal("linked names before definitions")
			}
			if !slices.Equal(rd.Uses[inside].Sites, []semantic.Span{second}) || !slices.Equal(rd.Uses[after].Sites, []semantic.Span{first, second}) || !slices.Equal(rd.Exit["x"].Sites, rd.Uses[after].Sites) {
				t.Fatalf("unexpected definitions %+v", rd)
			}
		case "names":
			for span, n := range map[semantic.Span]int{inside: 1, after: 2} {
				if got := c.Names[semantic.SourceLocation{Path: "app.py", Span: span}].Targets; len(got) != n {
					t.Errorf("name %v: %v, want %d", span, got, n)
				}
			}
			return
		}
	}
	t.Fatal("missing names pass")
}

// +case=Block-local storage and an outer parameter have different identities in the same CFG.
func TestTypeScriptFlowStages(t *testing.T) {
	const src = "import { Event } from './lib'; function send(x: unknown) { if (!(x instanceof Event)) return; { let x = other; x.send() } x.send() }"
	c := startProgram(t, map[string]string{"app.ts": src, "lib.ts": "export class Event { send() {} }"})
	token := func(pos int) semantic.Span { return semantic.Span{Start: pos, End: pos + 1} }
	inner := token(strings.Index(src, "x.send"))
	outer := token(strings.LastIndex(src, "x.send"))
	param := token(strings.Index(src, "x: unknown"))
	variable := token(strings.Index(src, "x = other"))
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "control flow":
			if len(c.Flow["app.ts"].Operands) != 1 || len(c.Index.Reaching) != 0 {
				t.Fatal("expected guard syntax before reaching definitions")
			}
		case "reaching definitions":
			uses := c.Index.Reaching["app.ts"].Uses
			if !slices.Equal(uses[inner].Sites, []semantic.Span{variable}) || !slices.Equal(uses[outer].Sites, []semantic.Span{param}) {
				t.Fatalf("wrong definitions %v", uses)
			}
		case "type narrowing":
			narrowed := c.Narrowed["app.ts"]
			if len(narrowed) != 1 || narrowed[outer].Instance.Symbol.Anchor != semantic.DeclarationRef("lib.ts", 0) {
				t.Fatalf("wrong guards %+v", narrowed)
			}
			return
		}
	}
	t.Fatal("missing type narrowing phase")
}
