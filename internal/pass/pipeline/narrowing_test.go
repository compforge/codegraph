package pipeline

import (
	"reflect"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=The guard class, narrowed instance, selected method and call are separate semantic facts.
// +link=component://docs/compiler.md
func TestPythonNarrowingStages(t *testing.T) {
	const src = "from lib import Message as Event\ndef send(x): return x.encode() if isinstance(x, Event) else x\n"
	c := startProgram(t, map[string]string{"app.py": src, "lib.py": "class Message:\n    def encode(self):pass\n"})
	site := func(name string) ir.SourceLocation {
		start := strings.LastIndex(src, name)
		return ir.SourceLocation{Path: "app.py", Span: ir.Span{Start: start, End: start + len(name)}}
	}
	guard, member := site("Event"), site("encode")
	start := strings.Index(src, "x.encode")
	receiver := ir.Span{Start: start, End: start + 1}
	class := ir.DeclarationRef("lib.py", 0)
	method := ir.DeclarationRef("lib.py", 1)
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
			types := c.Values.Read(ir.ExpressionKey{Path: guard.Path, Span: guard.Span})
			if len(types) != 1 || len(types[0].Layers) != 1 || types[0].Layers[0] != ir.ClassValueLayer || len(c.Narrowed) != 0 {
				t.Fatalf("guard type: %+v", types)
			}
		case "flow conditions":
			cond := c.Conditions["app.py"][receiver]
			if len(cond) != 1 || !cond[0].Positive || cond[0].Kind != ir.InstanceOf || cond[0].Class == nil || cond[0].Class.Symbol.Anchor != class || len(c.Narrowed) != 0 {
				t.Fatalf("expected bound condition before narrowing: %+v", cond)
			}
		case "type narrowing":
			typ := c.Narrowed["app.py"][receiver]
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
	site := func(name string) ir.SourceLocation {
		start := strings.Index(src, name)
		return ir.SourceLocation{Path: "read.ts", Span: ir.Span{Start: start, End: start + len(name)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "control flow":
			flow := c.Flow["read.ts"]
			var tags []ir.Literal
			f := c.Scope.Files["model.ts"]
			for _, d := range f.Declarations {
				if d.Name == "kind" {
					if lit := f.Values.Values[d.NameSpan].Literal; lit != nil {
						tags = append(tags, *lit)
					}
				}
			}
			var guards int
			for _, block := range flow.Blocks {
				for _, edge := range block.Successors {
					if edge.Guard != nil && edge.Guard.Kind == ir.LiteralMatch && edge.Guard.Member == "kind" && edge.Guard.Positive == edge.Truth {
						guards++
					}
				}
			}
			if !reflect.DeepEqual(tags, []ir.Literal{{Kind: "string", Value: "a"}, {Kind: "string", Value: "b"}}) || guards != 2 || len(flow.Operands) != 0 {
				t.Fatalf("tags %v, flow %+v", tags, flow)
			}
		case "flow conditions":
			for _, name := range []string{"left", "right"} {
				x := strings.Index(src, "x."+name)
				root := ir.Span{Start: x, End: x + 1}
				got := c.Conditions["read.ts"][root]
				want := ir.Predicate{Kind: ir.LiteralMatch, Member: "kind", Values: ir.LiteralSet{{Kind: "string", Value: "a"}: {}}, Positive: name == "left"}
				if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
					t.Fatalf("%s: %v", name, got)
				}
				if _, ok := c.Values.Lookup(ir.ExpressionKey{Path: "read.ts", Span: root}); ok {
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

// +case=Both branches share the tag declaration. Only the receiver at a
// guarded load selects a concrete instantiation.
// +link=component://docs/analysis.md#控制流与类型收窄
func TestInheritedDiscriminantStages(t *testing.T) {
	const model = `export interface Tag<K> {kind: K}
interface Base<T> extends Tag<T> {}
interface A extends Base<"a"> {message: string}
interface B extends Base<"b"> {message: string}
export type Result = A | B`
	const use = `import type { Result } from "./model"
function run(r: Result) { if (r.kind === "a") return r.message; return r.message }`
	c := startProgram(t, map[string]string{"model.ts": model, "use.ts": use})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		for offset, want := range map[int]string{strings.Index(use, "r.message"): "A", strings.LastIndex(use, "r.message"): "B"} {
			key := ir.ExpressionKey{Path: "use.ts", Span: ir.Span{Start: offset, End: offset + 1}}
			values := c.Values.Read(key)
			if len(values) != 1 || !values[0].Symbol.Anchor.IsDeclaration() || c.Index.Entities[values[0].Symbol.Anchor].Name != want {
				t.Fatalf("load %v got %v, want %s", key, values, want)
			}
		}
		root := strings.Index(use, "r.kind")
		before := c.Values.Read(ir.ExpressionKey{Path: "use.ts", Span: ir.Span{Start: root, End: root + 1}})
		if len(before) != 1 || before[0].Compound == nil || len(before[0].Compound.Parts) != 2 {
			t.Fatalf("comparison lost alternatives: %v", before)
		}
		return
	}
	t.Fatal("missing inference pass")
}
