package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Read and exit definitions are available before any import is linked.
// +link=component://docs/compiler/README.md
func TestReachingDefinitionsBeforeLinking(t *testing.T) {
	const src = "from a import run as x\nif flag:\n    from b import run as x\n    x()\nx()\n"
	c := startProgram(t, map[string]string{"app.py": src, "a.py": "def run(): pass", "b.py": "def run(): pass"})
	token := func(start int) ir.Span { return ir.Span{Start: start, End: start + 1} }
	first, second := token(strings.Index(src, "x")), token(strings.LastIndex(src, "as x")+3)
	inside, after := token(strings.Index(src, "x()")), token(strings.LastIndex(src, "x()"))
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "reaching definitions":
			if f := c.Files["app.py"]; f.StructuredFlow != nil || f.Lexical == nil {
				t.Fatal("expected lexical inputs without structured flow before linking")
			}
			if len(c.Preparation.GuardFlows) != 0 {
				t.Fatal("unguarded control flow retained after solving")
			}
			for _, item := range c.ModuleItems["app.py"] {
				if c.Nodes[item.Ref].BoundImport() != nil {
					t.Fatal("linked import before reaching definitions")
				}
			}
			rd := c.Reaching["app.py"]
			if len(c.Preparation.ExportRules) != 0 || len(c.Resolution.Names) != 0 {
				t.Fatal("linked names before definitions")
			}
			if !slices.Equal(rd.Uses[inside].Sites, []ir.Span{second}) || !slices.Equal(rd.Uses[after].Sites, []ir.Span{first, second}) || !slices.Equal(rd.Exit["x"].Sites, rd.Uses[after].Sites) {
				t.Fatalf("unexpected definitions %+v", rd)
			}
		case "names":
			for span, n := range map[ir.Span]int{inside: 1, after: 2} {
				if got := c.Resolution.Names.At(ir.SourceLocation{Path: "app.py", Span: span}).Targets; len(got) != n {
					t.Errorf("name %v: %v, want %d", span, got, n)
				}
			}
			return
		}
	}
	t.Fatal("missing names pass")
}

// +case=The checker narrows only the outer parameter. The later shared
// CFG preserves the exact stores without solving either receiver again.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestTypeScriptFlowStages(t *testing.T) {
	const src = "import { Event } from './lib'; function send(x: unknown) { if (!(x instanceof Event)) return; { let x = other; x.send() } x.send() }"
	token := func(pos int) ir.Span { return ir.Span{Start: pos, End: pos + 1} }
	inner := token(strings.Index(src, "x.send"))
	outer := token(strings.LastIndex(src, "x.send"))
	param := token(strings.Index(src, "x: unknown"))
	variable := token(strings.Index(src, "x = other"))
	at := func(span ir.Span) ir.SourceLocation { return ir.SourceLocation{Path: "app.ts", Span: span} }
	method := func(span ir.Span) ir.SourceLocation { return at(ir.Span{Start: span.Start + 2, End: span.Start + 6}) }
	for _, demand := range []bool{false, true} {
		c := startProgram(t, map[string]string{"app.ts": src, "lib.ts": "export class Event { send() {} }"})
		c.Plan.DemandDriven = demand
		var stages []string
		steps := 0
		for _, step := range c.passes() {
			if err := step.run(t.Context()); err != nil {
				t.Fatalf("%s demand=%v: %v", step.name, demand, err)
			}
			if steps > 0 && c.Values.Steps != steps {
				t.Fatalf("%s repeated type work %d -> %d", step.name, steps, c.Values.Steps)
			}
			switch step.name {
			case "type narrowing":
				t.Fatal("unexpected second narrowing pass")
			case "names":
				if c.Resolution.Names.At(at(inner)).ValueSite != at(variable) || c.Resolution.Names.At(at(outer)).ValueSite != at(param) {
					t.Fatalf("lexical identities: %v", c.Resolution.Names)
				}
			case "inference":
				steps = c.Values.Steps
				if steps == 0 || len(c.Preparation.GuardFlows) != 0 || len(c.Reaching) != 0 || len(c.Calls) != 0 {
					t.Fatalf("inference steps=%d flow=%v reaching=%v calls=%v", steps, c.Preparation.GuardFlows, c.Reaching, c.Calls)
				}
				checkSourceMember(t, c, "app.ts", method(outer).Start, "lib.ts", "Event", "send")
				typ := c.Values.Read(ir.ExpressionKey{Path: "app.ts", Span: outer})
				owner := ir.DeclarationRef("lib.ts", 0)
				if len(typ) != 1 || typ[0].Symbol.Anchor != owner || c.Selections[method(outer)].Receiver.Symbol.Anchor != owner || c.Selections[method(inner)].HasResult() {
					t.Fatalf("crossed receiver identities: %v %+v", typ, c.Selections)
				}
			case "classify applications", "reaching definitions":
				if sites := c.Calls["app.ts"]; len(sites) != 2 || len(sites[0].Targets) != 0 || len(sites[1].Targets) != 0 {
					t.Fatalf("%s prematurely resolved calls %+v", step.name, sites)
				}
				if step.name == "classify applications" {
					if len(c.Preparation.GuardFlows) != 0 || len(c.Reaching) != 0 {
						t.Fatal("unexpected early control flow")
					}
				} else {
					if len(c.Preparation.GuardFlows) != 0 {
						t.Fatal("retained CFG after computing reaching definitions")
					}
					uses := c.Reaching["app.ts"].Uses
					if uses[inner].MayBeUnbound || uses[outer].MayBeUnbound || !slices.Equal(uses[inner].Sites, []ir.Span{variable}) || !slices.Equal(uses[outer].Sites, []ir.Span{param}) {
						t.Fatalf("wrong definitions %v", uses)
					}
				}
			case "calls":
				if len(c.Calls["app.ts"]) != 2 {
					t.Fatal(c.Calls)
				}
				for _, call := range c.Calls["app.ts"] {
					site := at(c.Scope.Files["app.ts"].Calls[call.Ordinal].NameSpan)
					if site == method(outer) {
						if len(call.Targets) != 1 || call.Targets[0].Target != c.Selections[site].Members[0].Ref {
							t.Fatal("wrong outer call", call)
						}
					} else if site != method(inner) || len(call.Targets) != 0 {
						t.Fatal("wrong inner call", call)
					}
				}
			default:
				continue
			}
			stages = append(stages, step.name)
		}
		if !slices.Equal(stages, []string{"names", "inference", "classify applications", "reaching definitions", "calls"}) {
			t.Fatal(stages)
		}
	}
}

// +case=The final read sees both continuing writes, never the overwritten initializer.
// +link=component://docs/compiler/analysis.md#到达定义
func TestReassignedReceiverDefinitions(t *testing.T) {
	const src = "function f(flag:boolean){let x = old; x = first; if(flag) x = second; x.save()}"
	token := func(text string) ir.Span { p := strings.Index(src, text); return ir.Span{Start: p, End: p + 1} }
	for _, demand := range []bool{false, true} {
		c := startProgram(t, map[string]string{"app.ts": src})
		c.Plan.DemandDriven = demand
		found := false
		for _, step := range c.passes() {
			if err := step.run(t.Context()); err != nil {
				t.Fatalf("%s demand=%v: %v", step.name, demand, err)
			}
			if step.name != "reaching definitions" {
				continue
			}
			got := c.Reaching["app.ts"].Uses[token("x.save")]
			if got.MayBeUnbound || !slices.Equal(got.Sites, []ir.Span{token("x = first"), token("x = second")}) {
				t.Fatalf("demand=%v: %+v", demand, got)
			}
			found = true
			break
		}
		if !found {
			t.Fatal("missing reaching definitions")
		}
	}
}

// +case=Value sources are available before linking and keep each operand's
// original site. A partially initialized read has no complete source set.
// +link=component://docs/compiler/analysis.md#局部值流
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
