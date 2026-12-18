package compiler

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/semantic"
)

// +case=The guard class, narrowed instance, selected method and call are separate semantic facts.
// +link=component://docs/compiler.md
func TestPythonNarrowingStages(t *testing.T) {
	const src = "from lib import Message as Event\ndef send(x): return x.encode() if isinstance(x, Event) else x\n"
	c := startProgram(t, map[string]string{"app.py": src, "lib.py": "class Message:\n    def encode(self):pass\n"})
	site := func(name string) semantic.SourceLocation {
		start := strings.LastIndex(src, name)
		return semantic.SourceLocation{Path: "app.py", Span: semantic.Span{Start: start, End: start + len(name)}}
	}
	guard, member := site("Event"), site("encode")
	start := strings.Index(src, "x.encode")
	receiver := semantic.Span{Start: start, End: start + 1}
	class := semantic.DeclarationRef("lib.py", 0)
	method := semantic.DeclarationRef("lib.py", 1)
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "control flow":
			flow := c.Flow["app.py"]
			if flow.Operands[guard.Span].Name != "Event" || len(c.Names) != 0 {
				t.Fatalf("flow: %+v", flow)
			}
		case "names":
			if targets := c.Names[guard].Targets; len(targets) != 1 || targets[0].Ref != class {
				t.Fatalf("test operand: %+v", targets)
			}
		case "guard operands":
			types := c.Values.Read(semantic.ExpressionKey{Path: guard.Path, Span: guard.Span})
			if len(types) != 1 || len(types[0].Layers) != 1 || types[0].Layers[0] != semantic.ClassValueLayer || len(c.Narrowed) != 0 {
				t.Fatalf("guard type: %+v", types)
			}
		case "type narrowing":
			typ := c.Narrowed["app.py"][receiver].Instance
			if typ.Symbol.Anchor != class || len(typ.Layers) != 0 || len(c.Selections) != 0 {
				t.Fatalf("instance: %+v", typ)
			}
		case "inference":
			sel := c.Selections[member]
			if len(sel.Members) != 1 || sel.Members[0].Ref != method || len(c.Calls) != 0 {
				t.Fatalf("selector: %+v", sel)
			}
		case "references":
			if b := c.CalleeAt("app.py", member.Span); b == nil || len(b.Targets) != 1 || b.Targets[0].Ref != method {
				t.Fatalf("reference: %+v", b)
			}
		case "calls":
			for call, expr := range c.CandidateCalls(c.Scope.Files["app.py"]) {
				if expr.NameSpan == member.Span && len(call.Targets) == 1 && call.Targets[0].Target == method {
					return
				}
			}
		}
	}
	t.Fatal("missing narrowed call")
}

// +case=Carry complementary predicates to loads before solving the receiver.
// +link=component://docs/analysis.md
func TestDiscriminantStages(t *testing.T) {
	const model = `export interface A {kind: "a"; left: string}
export interface B {kind: "b"; right: string}
export type Both = A | B`
	const src = `import { Both } from "./model"; function read(x: Both) { if(x.kind==="a"){return x.left} return x.right }`
	c := startProgram(t, map[string]string{"read.ts": src, "model.ts": model})
	site := func(name string) semantic.SourceLocation {
		start := strings.Index(src, name)
		return semantic.SourceLocation{Path: "read.ts", Span: semantic.Span{Start: start, End: start + len(name)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "control flow":
			flow := c.Flow["read.ts"]
			domains := c.Scope.Files["model.ts"].Values.LiteralDomains
			var guards int
			for _, block := range flow.Blocks {
				for _, edge := range block.Successors {
					if edge.Guard != nil && edge.Guard.Test.Member == "kind" && edge.Guard.Test.Exclude != edge.Truth {
						guards++
					}
				}
			}
			if len(domains) != 2 || guards != 2 || len(flow.Operands) != 0 {
				t.Fatalf("domains %v, flow %+v", domains, flow)
			}
		case "type narrowing":
			for _, name := range []string{"left", "right"} {
				x := strings.Index(src, "x."+name)
				root := semantic.Span{Start: x, End: x + 1}
				got := c.Narrowed["read.ts"][root].Tests
				want := semantic.Discriminant{Member: "kind", Value: semantic.Literal{Kind: "string", Value: "a"}, Exclude: name == "right"}
				if len(got) != 1 || got[0] != want {
					t.Fatalf("%s: %v", name, got)
				}
				if _, ok := c.Values.Lookup(semantic.ExpressionKey{Path: "read.ts", Span: root}); ok {
					t.Fatalf("receiver of %s solved before inference", name)
				}
			}
		case "inference":
			if len(c.Selections[site("kind")].Parts) != 2 {
				t.Fatal("comparison lost a branch")
			}
			for _, name := range []string{"left", "right"} {
				got := c.Selections[site(name)].Members
				if len(got) != 1 || got[0].Ref.Path != "model.ts" || c.Scope.Files["model.ts"].Declarations[got[0].Ref.Declaration].Name != name {
					t.Fatalf("%s: %v", name, got)
				}
			}
		}
	}
}
