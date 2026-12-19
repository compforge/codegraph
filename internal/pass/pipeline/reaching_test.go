package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Read and exit definitions are available before any import is linked.
// +link=component://docs/compiler.md
func TestReachingDefinitionsBeforeLinking(t *testing.T) {
	const src = "from a import run as x\nif flag:\n    from b import run as x\n    x()\nx()\n"
	c := startProgram(t, map[string]string{"app.py": src, "a.py": "def run(): pass", "b.py": "def run(): pass"})
	x := c.Index
	token := func(start int) ir.Span { return ir.Span{Start: start, End: start + 1} }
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
			if !slices.Equal(rd.Uses[inside].Sites, []ir.Span{second}) || !slices.Equal(rd.Uses[after].Sites, []ir.Span{first, second}) || !slices.Equal(rd.Exit["x"].Sites, rd.Uses[after].Sites) {
				t.Fatalf("unexpected definitions %+v", rd)
			}
		case "names":
			for span, n := range map[ir.Span]int{inside: 1, after: 2} {
				if got := c.Names[ir.SourceLocation{Path: "app.py", Span: span}].Targets; len(got) != n {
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
	token := func(pos int) ir.Span { return ir.Span{Start: pos, End: pos + 1} }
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
			if !slices.Equal(uses[inner].Sites, []ir.Span{variable}) || !slices.Equal(uses[outer].Sites, []ir.Span{param}) {
				t.Fatalf("wrong definitions %v", uses)
			}
		case "type narrowing":
			narrowed := c.Narrowed["app.ts"]
			if len(narrowed) != 1 || narrowed[outer].Symbol.Anchor != ir.DeclarationRef("lib.ts", 0) {
				t.Fatalf("wrong guards %+v", narrowed)
			}
			return
		}
	}
	t.Fatal("missing type narrowing phase")
}

// +case=Value sources are available before linking and keep each operand's
// original site. A partially initialized read has no complete source set.
// +link=component://docs/analysis.md#局部值流
func TestLocalValueSources(t *testing.T) {
	const src = `function run(flag: boolean) {
		let x
		if (flag) x = first()
		x.save()
		x = second()
		if (flag) x = third()
		x.save()
	}`
	c := startProgram(t, map[string]string{"app.ts": src})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "reaching definitions" {
			continue
		}
		sources := func(start int) []ir.Span {
			return c.ValueSources(ir.SourceLocation{Path: "app.ts", Span: ir.Span{Start: start, End: start + 1}})
		}
		if got := sources(strings.Index(src, "x.save")); len(got) != 0 {
			t.Fatalf("incomplete read has sources %v", got)
		}
		var got []string
		for _, at := range sources(strings.LastIndex(src, "x.save")) {
			got = append(got, src[at.Start:at.End])
		}
		slices.Sort(got)
		if !slices.Equal(got, []string{"second()", "third()"}) {
			t.Fatalf("unexpected sources %v", got)
		}
		return
	}
	t.Fatal("missing reaching definitions")
}
