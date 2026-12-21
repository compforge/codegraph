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
			if len(cond) != 1 || !cond[0].Positive || cond[0].Kind != ir.InstanceOf || cond[0].Target == nil || cond[0].Target.Symbol.Anchor != class || len(c.Narrowed) != 0 {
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

// +case=The path excludes a category before inference. A captured
// use inherits the guard without changing the parameter declaration.
// +link=component://docs/analysis.md#运行时类型检查
func TestRuntimeGuardStages(t *testing.T) {
	const src = `import {Row} from "./model"
export function later(x: Row | number) {
  if (typeof x === "number") return
  return () => x.save()
}`
	c := startProgram(t, map[string]string{"use.ts": src, "model.ts": "export class Row { save(){} }"})
	at := strings.Index(src, "x.save")
	key := ir.ExpressionKey{Path: "use.ts", Span: ir.Span{Start: at, End: at + 1}}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "flow conditions":
			cond := c.Conditions[key.Path][key.Span]
			if len(cond) != 1 || cond[0].Kind != ir.RuntimeCheck || !cond[0].Positive || cond[0].Kinds != ir.AnyRuntimeKind&^ir.MayBeNumber {
				t.Fatalf("conditions: %+v", cond)
			}
			if _, ok := c.Values.Lookup(key); ok {
				t.Fatal("early value")
			}
		case "inference":
			start := strings.Index(src, "x:")
			decl := c.Values.Read(ir.DeclarationTypeKey(key.Path, ir.Span{Start: start, End: start + 1}))
			got := c.Values.Read(key)
			if len(decl) != 1 || decl[0].Compound == nil || len(got) != 1 || got[0].Symbol.Anchor.Path != "model.ts" {
				t.Fatalf("declaration %v, load %v", decl, got)
			}
			return
		}
	}
	t.Fatal("missing inference pass")
}

// +case=Flow establishes the container at this load. Inference preserves
// the declared top type and solves the element from the predicate separately.
// +link=component://docs/analysis.md#部分类型信息
func TestArrayGuardStages(t *testing.T) {
	const src = `import { isRow } from "./model"
export function use(input: unknown) {
  if (!Array.isArray(input)) return
  input.find(isRow)?.save()
}`
	const model = `class Row { save() {} }
export function isRow(x: unknown): x is Row { return x instanceof Row }`
	c := startProgram(t, map[string]string{"use.ts": src, "model.ts": model})
	at := func(expr string) ir.Span {
		i := strings.LastIndex(src, expr)
		return ir.Span{Start: i, End: i + len(expr)}
	}
	load := at("input")
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "flow conditions":
			guards := c.Conditions["use.ts"][load]
			if len(guards) != 1 || guards[0].Kind != ir.RuntimeCheck || guards[0].Kinds != ir.MayBeArray || !guards[0].Positive {
				t.Fatalf("guards: %+v", guards)
			}
		case "inference":
			start := strings.Index(src, "input:")
			decl := c.Values.Read(ir.DeclarationTypeKey("use.ts", ir.Span{Start: start, End: start + len("input")}))
			if len(decl) != 1 || !decl[0].IsUnknown() {
				t.Fatalf("declaration: %+v", decl)
			}
			array := c.Values.Read(ir.ExpressionKey{Path: "use.ts", Span: load})
			if len(array) != 1 || array[0].Intrinsic != ir.Unknown || !reflect.DeepEqual(array[0].Layers, []ir.TypeLayer{ir.ArrayLayer}) || array[0].Confidence != ir.Constrained {
				t.Fatalf("load: %+v", array)
			}
			result := c.Values.Read(ir.ExpressionKey{Path: "use.ts", Span: at("input.find(isRow)")})
			if len(result) != 1 || result[0].Symbol.Anchor.Path != "model.ts" || len(c.Calls) != 0 {
				t.Fatalf("result: %+v, calls: %d", result, len(c.Calls))
			}
			return
		}
	}
	t.Fatal("missing inference pass")
}

// +case=Control flow proves absence impossible before a type is available.
// Only the guarded load is narrowed. The original declaration remains reusable.
// +link=component://docs/analysis.md#空值收窄
func TestNullishGuardStages(t *testing.T) {
	const src = `import {Row} from "./model"
export function run(row:Row, flag:boolean){
 const x=flag?{item:row}:{}
 const saved=x.item
 if (!saved) return
 saved.save()
}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": "export class Row{save(){}}"})
	at := func(i int) ir.Span { return ir.Span{Start: i, End: i + len("saved")} }
	load := at(strings.LastIndex(src, "saved"))
	decl := at(strings.Index(src, "saved"))
	key := ir.ExpressionKey{Path: "app.ts", Span: load}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "flow conditions":
			cond := c.Conditions["app.ts"][load]
			if len(cond) != 1 || cond[0].Kind != ir.RuntimeCheck || cond[0].Kinds != ir.MayBePresent || !cond[0].Positive {
				t.Fatalf("guard: %+v", cond)
			}
			if _, ok := c.Values.Lookup(key); ok {
				t.Fatal("receiver inferred before the inference pass")
			}
		case "inference":
			got := c.Values.Read(key)
			if len(got) != 1 || got[0].Symbol.Anchor.Path != "model.ts" || got[0].Compound != nil || len(c.Calls) != 0 {
				t.Fatalf("guarded load: %+v, calls: %d", got, len(c.Calls))
			}
			original := c.Values.Read(ir.DeclarationTypeKey("app.ts", decl))
			if len(original) != 1 || original[0].Compound == nil || len(original[0].Compound.Parts) != 2 || original[0].Compound.Parts[1].Intrinsic != ir.Undefined {
				t.Fatalf("declaration: %+v", original)
			}
			return
		}
	}
	t.Fatal("missing inference pass")
}

// +case=Lowering retains the label's operand until import binding.
// Both polarities receive the same constant before flow analysis.
// +link=component://docs/languages.md#联合类型的条件收窄
func TestEnumDiscriminantStages(t *testing.T) {
	const model = `export enum Kind { Ready=1 }
export type Event={kind: Kind.Ready; data:string} | {kind:2}`
	const src = `import { Kind as K, type Event } from "./model"
function read(x:Event){switch(x.kind){case K.Ready:return x.data}}`
	c := startProgram(t, map[string]string{"read.ts": src, "model.ts": model})
	start := strings.Index(src, "K.Ready")
	label := ir.Span{Start: start, End: start + len("K.Ready")}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "control flow" && step.name != "guard operands" {
			continue
		}
		var want ir.LiteralSet
		if step.name == "guard operands" {
			want = ir.LiteralSet{{Kind: "number", Value: "1"}: {}}
		}
		count := 0
		for _, block := range c.Flow["read.ts"].Blocks {
			for _, edge := range block.Successors {
				if g := edge.Guard; g != nil && g.Operand == label {
					count++
					if g.Positive != edge.Truth || !reflect.DeepEqual(g.Values, want) {
						t.Fatalf("%s: %+v", step.name, g)
					}
				}
			}
		}
		if count != 2 {
			t.Fatalf("%s: %d guards", step.name, count)
		}
	}
}

// +case=Object tags refine loads of the annotated variable. The
// property selected by a destructuring read still belongs to the model.
// +link=component://docs/languages.md#联合类型的条件收窄
func TestObjectAssignmentStages(t *testing.T) {
	const model = `export type Entry = {kind:"empty"} | {kind:"data"; value:string}`
	const src = `import type {Entry} from "./model"
function read(other: Entry, value: string) {
 let e:Entry = {kind:"data",value}
 let {value:local}=e
 e=other
 return e.value
}`
	c := startProgram(t, map[string]string{"model.ts": model, "read.ts": src})
	at := func(key string) ir.Span {
		start := strings.Index(src, key)
		return ir.Span{Start: start, End: start + 1}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "flow conditions":
			conditions := c.Conditions["read.ts"]
			want := ir.FlowCondition{{Kind: ir.LiteralMatch, Member: "kind", Positive: true, Values: ir.LiteralSet{{Kind: "string", Value: "data"}: {}}}}
			if !reflect.DeepEqual(conditions[at("e\n e=other")], want) || len(conditions[at("e.value")]) != 0 {
				t.Fatalf("unexpected conditions: %+v", conditions)
			}
		case "inference":
			start := strings.Index(src, "value:local")
			site := ir.SourceLocation{Path: "read.ts", Span: ir.Span{Start: start, End: start + len("value")}}
			got := c.Selections[site].Members
			if len(got) != 1 || got[0].Ref.Path != "model.ts" || c.Scope.Files["model.ts"].Declarations[got[0].Ref.Declaration].Name != "value" {
				t.Fatalf("expected declared property, got %+v", got)
			}
		}
	}
}

// +case=Call binding chooses the tested slot before the successful path
// carries a type from the predicate's module to the guarded load.
// +link=component://docs/analysis.md#控制流与类型收窄
func TestPredicateStages(t *testing.T) {
	t.Run("boolean result", func(t *testing.T) {
		checkPredicateStages(t, "value is Row { return value instanceof Row }", "if (!check(id,x)) return;", ir.TypeTest)
	})
	t.Run("normal return", func(t *testing.T) {
		checkPredicateStages(t, "asserts value is Row { if (!(value instanceof Row)) throw new Error() }", "check(id,x);", ir.Assertion)
	})
}

func checkPredicateStages(t *testing.T, result, statement string, kind ir.PredicateKind) {
	const model = `export class Row { save() {} }`
	api := `import { Row } from "./model"
export function isRow(key: string, value: unknown): ` + result
	src := `import {isRow as check} from "./api"
export function use(id:string, x:unknown) { ` + statement + ` x.save() }`
	c := startProgram(t, map[string]string{"model.ts": model, "api.ts": api, "use.ts": src})
	at := strings.Index(src, "x.save")
	load := ir.Span{Start: at, End: at + 1}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "guard operands":
			count := 0
			for _, b := range c.Flow["use.ts"].Blocks {
				for _, e := range b.Successors {
					if p := e.Guard; p != nil {
						count++
						if p.Kind != kind || !p.Positive || p.Variable.Name != "x" || p.Target == nil || p.Target.Symbol.Anchor.Path != "model.ts" {
							t.Fatalf("unexpected predicate %+v", p)
						}
					}
				}
			}
			if count != 1 {
				t.Fatalf("got %d guarded edges, want one", count)
			}
		case "flow conditions":
			if facts := c.Conditions["use.ts"][load]; len(facts) != 1 || facts[0].Kind != kind || !facts[0].Positive {
				t.Fatalf("missing predicate %+v", facts)
			}
		case "type narrowing":
			if got := c.Narrowed["use.ts"][load]; got.Symbol.Anchor.Path != "model.ts" || got.Confidence != ir.Constrained {
				t.Fatalf("unexpected type %+v", got)
			}
		}
	}
}
