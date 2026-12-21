package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=An extracted method depends on its receiver before calls are
// published. A signature-only parameter supplies a result without a target.
// +link=component://docs/analysis.md#函数值绑定
func TestCallableValueInference(t *testing.T) {
	const src = `import {Service, Row} from "./model"
export function run(s:Service<Row>, task:()=>Row) {
  const f=s.load
  f().save()
  task().save()
}`
	const model = `export interface Service<T>{load():T}
export class Row{save(){}}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	site := func(token string) ir.SourceLocation {
		start := strings.LastIndex(src, token)
		return ir.SourceLocation{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(token)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "callables":
			b := c.Callables[site("f")]
			if len(b.Operands) != 1 || b.Operands[0] != site("s.load") || len(b.Targets) != 0 || len(c.Selections) != 0 {
				t.Fatalf("method copy: %+v", b)
			}
			if _, ok := c.Callables[site("task")]; ok {
				t.Fatal("signature supplied a target")
			}
		case "inference":
			if len(c.Calls) != 0 {
				t.Fatal("calls published before inference")
			}
			key := func(token string) ir.ExpressionKey { return ir.ExpressionKey{Path: "app.ts", Span: site(token).Span} }
			value := c.Values.Read(key("s.load"))
			if len(value) != 1 || len(value[0].Bindings) == 0 || c.Index.Entities[value[0].Symbol.Anchor].Name != "load" {
				t.Fatalf("unbound method: %+v", value)
			}
			for call, source := range map[string]string{"f()": "s.load", "task()": "task"} {
				fact, ok := c.Values.Lookup(key(call))
				if !ok || !slices.Contains(fact.Inputs, key(source)) || len(fact.Types) != 1 || c.Index.Entities[fact.Types[0].Symbol.Anchor].Name != "Row" {
					t.Fatalf("%s: %+v", call, fact)
				}
			}
			return
		}
	}
	t.Fatal("missing inference")
}

// +case=One selector keeps the original property for navigation and the
// last assignment for both its result and its eventual call target.
// +link=component://docs/analysis.md#属性中的函数值
func TestStoredCallableStages(t *testing.T) {
	t.Run("literal", func(t *testing.T) { checkStoredCallableStages(t, "const task={execute:missing}", false) })
	t.Run("method", func(t *testing.T) { checkStoredCallableStages(t, "const task=new Task()", true) })
}

func checkStoredCallableStages(t *testing.T, setup string, method bool) {
	t.Helper()
	const model = `export class Row { save(){} }
export class Task {execute():unknown {throw 0}}
export function load(){return new Row()}`
	src := `import {load,Task} from "./model"
export function run(){
 ` + setup + `
 task.execute=load
 task.execute().save()
}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	last := func(text string) ir.Span {
		i := strings.LastIndex(src, text)
		return ir.Span{Start: i, End: i + len(text)}
	}
	site := ir.SourceLocation{Path: "app.ts", Span: last("execute")}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "inference":
			s := c.Selections[site]
			if method {
				if len(s.Members) != 1 || s.Members[0].Path != "model.ts" || c.Index.Entities[s.Members[0].Ref].Name != "execute" {
					t.Fatalf("missing method declaration: %+v", s.Members)
				}
			} else if s.Property == nil || s.Property.Start != strings.Index(src, "execute") {
				t.Fatalf("missing literal property: %+v", s.Property)
			}
			if s.Writes == nil || s.Writes.Initial || !slices.Equal(s.Writes.Sites, []ir.Span{last("load")}) {
				t.Fatalf("selection: %+v", s)
			}
			result, ok := c.Values.Lookup(ir.ExpressionKey{Path: "app.ts", Span: last("task.execute()")})
			if !ok || len(result.Types) != 1 || c.Index.Entities[result.Types[0].Symbol.Anchor].Name != "Row" || !slices.Contains(result.Inputs, ir.ExpressionKey{Path: "app.ts", Span: last("load")}) || len(c.Calls) != 0 {
				t.Fatalf("result: %+v", result)
			}
		case "calls":
			for _, call := range c.Calls["app.ts"] {
				if c.Scope.Files["app.ts"].Calls[call.Ordinal].NameSpan != site.Span {
					continue
				}
				if len(call.Targets) != 1 || c.Index.Entities[call.Targets[0].Target].Name != "load" || call.Targets[0].Basis != "callable_binding" {
					t.Fatalf("call: %+v", call)
				}
				return
			}
		}
	}
	t.Fatal("missing stored function call")
}

// +case=Only a uniquely bound synchronous setter can replace a literal
// property. Its argument belongs to the caller and the original facts
// remain reusable for later builds.
// +link=component://docs/analysis.md#成员值流
func TestMemberFlowStages(t *testing.T) {
	const model = `export function change(box, fn){box.run=fn}
export function maybe(box, fn){if(fn)box.run=fn}
export async function later(box, fn){box.run=fn}
export function* deferred(box, fn){box.run=fn}
export function load(){}`
	const src = `import {change,maybe,later,deferred,load} from "./model"
export function use(){
 const task={run:missing}
 const alias=task
 maybe(alias,load)
 later(alias,load)
 deferred(alias,load)
 change(alias,load)
 task.run()
}`
	c := startProgram(t, map[string]string{"app.tsx": src, "model.ts": model})
	last := func(token string) ir.Span {
		i := strings.LastIndex(src, token)
		return ir.Span{Start: i, End: i + len(token)}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		m := c.Index.Reaching["app.tsx"].Members
		switch step.name {
		case "callables":
			if len(m.Effects) != 0 || len(c.Scope.Files["model.ts"].Values.ParameterWrites) != 1 {
				t.Fatalf("unexpected summaries or premature effects: %+v", m.Effects)
			}
		case "member flow":
			write := m.Effects[last("alias")]
			if len(m.Effects) != 1 || write.Name != "run" || write.Source != last("load") || write.Receiver != last("alias") || len(c.Scope.Files["app.tsx"].Values.MemberWrites) != 0 {
				t.Fatalf("effect: %+v", m.Effects)
			}
		case "inference":
			s := c.Selections[ir.SourceLocation{Path: "app.tsx", Span: last("run")}]
			if s.Writes == nil || s.Writes.Initial || !slices.Equal(s.Writes.Sites, []ir.Span{last("load")}) {
				t.Fatalf("selection: %+v", s)
			}
		case "calls":
			for _, call := range c.Calls["app.tsx"] {
				if c.Scope.Files["app.tsx"].Calls[call.Ordinal].NameSpan == last("run") && len(call.Targets) == 1 && c.Index.Entities[call.Targets[0].Target].Name == "load" {
					return
				}
			}
		}
	}
	t.Fatal("missing call through updated receiver")
}

// +case=A computed callee and the last call inside its body have distinct
// callable bindings before application classification.
// +link=component://docs/analysis.md#函数值绑定
func TestGoLiteralCallableBinding(t *testing.T) {
	const src = "package p; func work(){}; func run(){ f:=func(){work()}; alias:=f; (func(){alias()})() }"
	c := startProgram(t, map[string]string{"app.go": src})
	span := func(token string) ir.Span {
		i := strings.LastIndex(src, token)
		return ir.Span{Start: i, End: i + len(token)}
	}
	f := c.Scope.Files["app.go"]
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if step.name != "callables" {
			continue
		}
		if len(c.Calls) != 0 {
			t.Fatal("applications published before classification")
		}
		for use, literal := range map[string]string{"alias": "func(){work()}", "func(){alias()}": "func(){alias()}"} {
			i, ok := f.Values.FunctionLiterals[span(literal)]
			b := c.Callables[ir.SourceLocation{Path: f.Path, Span: span(use)}]
			if !ok || len(b.Targets) != 1 || b.Targets[0].Ref != ir.DeclarationRef(f.Path, i) || f.Declarations[i].Span != span(literal) || b.Basis != "callable_binding" {
				t.Fatalf("use %q bound to %+v, want %q", use, b, literal)
			}
		}
		return
	}
	t.Fatal("missing callables pass")
}
