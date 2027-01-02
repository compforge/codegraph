package pipeline

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=The guard class, narrowed instance, selected method and call are separate semantic facts.
// +link=component://docs/compiler/README.md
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
		case "reaching definitions":
			flow := c.Preparation.GuardFlows["app.py"]
			if flow.Operands[guard.Span].Name != "Event" || len(c.Resolution.Names) != 0 {
				t.Fatalf("flow: %+v", flow)
			}
		case "names":
			if targets := c.Resolution.Names.At(guard).Targets; len(targets) != 1 || targets[0].Ref != class {
				t.Fatalf("test operand: %+v", targets)
			}
		case "guard operands":
			types := c.Values.Read(ir.ExpressionKey{Path: guard.Path, Span: guard.Span})
			if len(types) != 1 || len(types[0].Layers) != 1 || types[0].Layers[0] != ir.ClassValueLayer || len(c.Preparation.Narrowed) != 0 {
				t.Fatalf("guard type: %+v", types)
			}
		case "flow conditions":
			if c.Preparation.GuardFlows["app.py"].Blocks != nil || c.Preparation.GuardFlows["app.py"].Operands[guard.Span].Name != "Event" {
				t.Fatal("only operands should survive condition solving")
			}
			cond := c.Preparation.Conditions["app.py"][receiver]
			if len(cond) != 1 || !cond[0].Positive || cond[0].Target == nil || cond[0].Target.Symbol.Anchor != class || len(c.Preparation.Narrowed) != 0 {
				t.Fatalf("expected bound condition before narrowing: %+v", cond)
			}
		case "type narrowing":
			typ := c.Preparation.Narrowed["app.py"][receiver]
			if typ.Symbol.Anchor != class || len(typ.Layers) != 0 || len(c.Selections) != 0 {
				t.Fatalf("instance: %+v", typ)
			}
		case "inference":
			sel := c.Selections[member]
			if len(sel.Members) != 1 || sel.Members[0].Ref != method || len(c.Calls) != 0 {
				t.Fatalf("selector: %+v", sel)
			}
		case "references":
			if b := calleeForTest(t, c.Graph, "app.py", "encode"); b == nil || len(b.Targets) != 1 || b.Targets[0].Ref != method {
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

// +case=The checker selects the corresponding declaration in each branch of a discriminated union.
// +link=component://docs/compiler/analysis.md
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
		if step.name != "inference" {
			continue
		}
		// Both declarations contribute the same key. The provider returns
		// only unique members, so the query has no selection here.
		at := site("kind")
		requested := false
		for _, i := range c.Preparation.MemberUses[at.Path] {
			if c.Scope.Files[at.Path].References[i].Span == at.Span {
				requested = true
				break
			}
		}
		if selection, bound := c.Selections[at]; !requested || bound {
			t.Fatalf("expected an admitted but ambiguous discriminant: requested=%v bound=%v selection=%+v", requested, bound, selection)
		}
		checkSourceMember(t, c, "read.ts", site("left").Span.Start, "model.ts", "A", "left")
		checkSourceMember(t, c, "read.ts", site("right").Span.Start, "model.ts", "B", "right")
		return
	}
	t.Fatal("missing inference pass")
}

// +case=The same property spelling on different branches maps to different owners.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestInheritedDiscriminantStages(t *testing.T) {
	const model = `export interface Tag<K> {kind: K}
interface Base<T> extends Tag<T> {}
interface A extends Base<"a"> {message: string}
interface B extends Base<"b"> {message: string}
export type Result = A | B`
	const use = `import type { Result } from "./model"
function run(r: Result) { if (r.kind === "a") return r.message; return r.message }`
	checkSelections(t, map[string]string{"model.ts": model, "use.ts": use}, func(c *compilation) {
		checkSourceMember(t, c, "use.ts", strings.Index(use, "message"), "model.ts", "A", "message")
		checkSourceMember(t, c, "use.ts", strings.LastIndex(use, "message"), "model.ts", "B", "message")
	})
}

// +spec=The SDK selects source declarations before calls bind, even when
// the shared pipeline has no local control-flow graph for these files.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func checkSelections(t *testing.T, sources map[string]string, check func(*compilation)) {
	t.Helper()
	for _, demand := range []bool{false, true} {
		c := startProgram(t, sources)
		c.Plan.DemandDriven = demand
		checked := false
		for _, step := range c.passes() {
			if err := step.run(t.Context()); err != nil {
				t.Fatalf("%s: %v", step.name, err)
			}
			if step.name == "inference" {
				if len(c.Calls) != 0 || len(c.Preparation.GuardFlows) != 0 {
					t.Fatalf("unexpected shared flow or early calls, demand=%v", demand)
				}
				check(c)
				checked = true
				break
			}
		}
		if !checked {
			t.Fatal("missing inference step")
		}
	}
}

func checkRowSave(t *testing.T, src, model string) {
	t.Helper()
	checkSelections(t, map[string]string{"use.ts": src, "model.ts": model}, func(c *compilation) {
		checkSourceMember(t, c, "use.ts", strings.LastIndex(src, "save"), "model.ts", "Row", "save")
	})
}

// +case=The path excludes a category before inference. A captured
// use inherits the guard without changing the parameter declaration.
// +link=component://docs/compiler/analysis.md#运行时类型检查
func TestRuntimeGuardStages(t *testing.T) {
	const src = `import {Row} from "./model"
export function later(x: Row | number) {
  if (typeof x === "number") return
  return () => x.save()
}`
	checkRowSave(t, src, "export class Row { save(){} }")
}

// +case=The array test and the predicate passed to find select the element method.
// +link=component://docs/compiler/analysis.md#部分类型信息
func TestArrayGuardStages(t *testing.T) {
	const src = `import { isRow } from "./model"
export function use(input: unknown) {
  if (!Array.isArray(input)) return
  input.find(isRow)?.save()
}`
	const model = `class Row { save() {} }
export function isRow(x: unknown): x is Row { return x instanceof Row }`
	checkRowSave(t, src, model)
}

// +case=Only the guarded read can use a potentially missing property.
// +link=component://docs/compiler/analysis.md#空值收窄
func TestNullishGuardStages(t *testing.T) {
	const src = `import {Row} from "./model"
export function run(row:Row, flag:boolean){
 const x=flag?{item:row}:{}
 const saved=x.item
 if (!saved) return
 saved.save()
}`
	checkRowSave(t, src, "export class Row { save(){} }")
}

// +case=An imported enum case selects a member only available on that branch.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestEnumDiscriminantStages(t *testing.T) {
	const model = `export enum Kind { Ready=1 }
export class Row { save(){} }
export type Event={kind: Kind.Ready; data:Row} | {kind:2}`
	const src = `import { Kind as K, type Event } from "./model"
function read(x:Event){switch(x.kind){case K.Ready:return x.data.save()}}`
	checkRowSave(t, src, model)
}

// +case=Object tags refine loads of the annotated variable. The
// property selected by a destructuring read still belongs to the model.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestObjectAssignmentStages(t *testing.T) {
	const model = `export type Entry = {kind:"empty"} | {kind:"data"; value:string}`
	const src = `import type {Entry} from "./model"
function read(other: Entry, value: string) {
 let e:Entry = {kind:"data",value}
 let {value:local}=e
 e=other
 return e.value
}`
	checkSelections(t, map[string]string{"model.ts": model, "read.ts": src}, func(c *compilation) {
		at := func(start int) ir.SourceLocation {
			return ir.SourceLocation{Path: "read.ts", Span: ir.Span{Start: start, End: start + len("value")}}
		}
		first := at(strings.Index(src, "value:local"))
		got := c.Selections[first].Members
		if len(got) != 1 || got[0].Ref.Path != "model.ts" || c.Scope.Files["model.ts"].Declarations[got[0].Ref.Declaration].Name != "value" {
			t.Errorf("destructured property: %+v", got)
		}
		if sel := c.Selections[at(strings.LastIndex(src, "value"))]; len(sel.Members) != 0 {
			t.Fatalf("stale selection after reassignment: %+v", sel)
		}
	})
}

// +case=Call binding chooses the tested slot before the successful path
// carries a type from the predicate's module to the guarded load.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestPredicateStages(t *testing.T) {
	t.Run("boolean result", func(t *testing.T) {
		checkPredicateStages(t, "value is Row { return value instanceof Row }", "if (!check(id,x)) return;")
	})
	t.Run("normal return", func(t *testing.T) {
		checkPredicateStages(t, "asserts value is Row { if (!(value instanceof Row)) throw new Error() }", "check(id,x);")
	})
}

func checkPredicateStages(t *testing.T, result, statement string) {
	const model = `export class Row { save() {} }`
	api := `import { Row } from "./model"
export function isRow(key: string, value: unknown): ` + result
	src := `import {isRow as check} from "./api"
export function use(id:string, x:unknown) { ` + statement + ` x.save() }`
	checkSelections(t, map[string]string{"model.ts": model, "api.ts": api, "use.ts": src}, func(c *compilation) {
		checkSourceMember(t, c, "use.ts", strings.LastIndex(src, "save"), "model.ts", "Row", "save")
	})
}

// +case=Conditional spread updates retain their value site. Only a
// reachable return of the same input supports the original declaration.
// +link=component://docs/frontend/typescript.md#局部值的来源
func TestReturnedUpdateOrigins(t *testing.T) {
	const model = `export type Row = {kind:"item"; id:string} | {kind:"empty"}
export { read } from "./main"`
	const update = `return {...row, id:"new"}`
	for _, tc := range []struct {
		name, branch string
		shared       bool
	}{
		{"original", "if (keep) return row; " + update, true},
		{"other input", "if (keep) return other; " + update, false},
		{"overridden", "try { return row } finally { " + update + " }", false},
		{"competing input", "if (keep) return row; if (skip) return other; " + update, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := `import type {Row} from "./data"
export function read(rows:Row[], other:Row, keep:boolean, skip:boolean) {
  const values = rows.map(row => {
    if(row.kind==="empty") return row
    ` + tc.branch + `
  })
  const value = values[0]
  if (value.kind==="item") return value.id
}`
			c := startProgram(t, map[string]string{"main.ts": src, "data.ts": model})
			at := strings.LastIndex(src, "id")
			site := ir.SourceLocation{Path: "main.ts", Span: ir.Span{Start: at, End: at + 2}}
			for _, step := range c.passes() {
				if err := step.run(t.Context()); err != nil {
					t.Fatalf("%s: %v", step.name, err)
				}
				if step.name != "inference" {
					continue
				}
				selection := c.Selections[site]
				if selection.Property == nil || selection.Property.Key.Start != strings.Index(src, "id:") {
					t.Fatalf("value source: %+v", selection)
				}
				decl, ok := c.Preparation.PropertyReferences[site]
				if ok != tc.shared || ok && (len(decl.Members) != 1 || decl.Members[0].Path != "data.ts") {
					t.Fatalf("shared field: %+v", decl)
				}
				return
			}
			t.Fatal("missing inference pass")
		})
	}
}
