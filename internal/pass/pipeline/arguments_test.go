package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Inference reads the actual expression before dispatch and keeps the shared signature symbolic.
// +link=component://docs/analysis.md#泛型实参推导
func TestTypeArgumentBeforeDispatch(t *testing.T) {
	const src = `import { id } from "./api"
class Item { save() {} }
export function run(item: Item) { id(item).save() }`
	c := startProgram(t, map[string]string{"app.ts": src, "api.ts": "export function id<T>(x: T): T { return x }"})
	site := func(name string) ir.SourceLocation {
		start := strings.LastIndex(src, name)
		return ir.SourceLocation{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(name)}}
	}
	call := site("id(item)")
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		key := ir.ExpressionKey{Path: call.Path, Span: call.Span, Role: ir.TypeArgument}
		value, ok := c.Values.Lookup(key)
		operand := ir.ExpressionKey{Path: call.Path, Span: site("item").Span}
		if !ok || len(value.Types) != 1 || value.Types[0].Symbol.Anchor.Path != "app.ts" || value.Types[0].Confidence != ir.Constrained || !slices.Contains(value.Inputs, operand) {
			t.Fatalf("type argument: %+v", value)
		}
		targets := c.Callables[site("id")].Targets
		if len(targets) != 1 {
			t.Fatal(targets)
		}
		sig := c.Signatures[targets[0].Ref]
		if len(sig.InferenceConstraints[0]) != 1 || sig.InferenceConstraints[0][0].Argument != 0 || sig.Parameters[0].Parameter.Owner.Path != "api.ts" || sig.Results[0].Parameter != sig.Parameters[0].Parameter {
			t.Fatalf("signature: %+v", sig)
		}
		if _, written := c.Scope.Files[call.Path].Values.TypeArguments[call.Span]; written || len(c.Calls) != 0 {
			t.Fatalf("written: %t, classified calls: %d", written, len(c.Calls))
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=Only a demanded receiver follows the chain U -> T -> Entity.
// +link=component://docs/analysis.md#泛型上界与成员查找
func TestTypeBoundInputs(t *testing.T) {
	const src = `import type { Entity } from "./model"
export function keep<T extends Entity, U extends T, V extends Entity>(x: U): U {
  x.save()
  return x
}`
	c := startProgram(t, map[string]string{"api.ts": src, "model.ts": "export interface Entity { save(): void }"})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		start := strings.Index(src, "x.save")
		receiver := ir.ExpressionKey{Path: "api.ts", Span: ir.Span{Start: start, End: start + 1}}
		types := c.Values.Read(receiver)
		if len(types) != 1 || types[0].Parameter.Slot != 1 {
			t.Fatalf("receiver: %+v", types)
		}
		u := types[0].Parameter
		first := ir.TypeParameter{Owner: u.Owner}
		unused := ir.TypeParameter{Owner: u.Owner, Slot: 2}
		bound, ok := c.Values.Lookup(u.BoundKey())
		if !ok || len(bound.Types) != 1 || bound.Types[0].Symbol.Anchor.Path != "model.ts" || !slices.Contains(bound.Inputs, first.BoundKey()) {
			t.Fatalf("bound: %+v", bound)
		}
		if _, ok := c.Values.Lookup(unused.BoundKey()); ok {
			t.Fatal("solved unused bound")
		}
		selected := c.Selections[ir.SourceLocation{Path: "api.ts", Span: ir.Span{Start: start + 2, End: start + 6}}]
		if !selected.Known || len(selected.Members) != 1 || selected.Members[0].Ref.Path != "model.ts" || selected.Receiver.Confidence != ir.Constrained {
			t.Fatalf("selection: %+v", selected)
		}
		for ref, sig := range c.Signatures {
			if ref.Path == "api.ts" && len(sig.Parameters) == 1 && sig.Parameters[0].Parameter == u && len(sig.Results) == 1 && sig.Results[0].Parameter == u {
				return
			}
		}
		t.Fatal("missing symbolic signature")
	}
	t.Fatal("missing inference pass")
}

// +case=The signature can point forward to another document. A callback
// consumes the referenced parameter before any calls are published.
// +link=component://docs/analysis.md#上下文类型
func TestTypeQuerySignature(t *testing.T) {
	const use = `export async function main(){
   const { visit: invoke } = await import("./api")
   invoke(row => row.save())
 }`
	c := startProgram(t, map[string]string{
		"use.ts": use,
		"api.ts": `import type { handle } from "./model"
export function visit(fn: typeof handle) {}`,
		"model.ts": `export interface Row { save(): void }
export function handle<T extends Row>(input: T) {}`,
	})
	at := func(name string) ir.Span {
		start := strings.Index(use, name)
		return ir.Span{Start: start, End: start + len(name)}
	}
	expected := ir.ExpectedTypeKey("use.ts", at("row"))
	var parameter ir.Type
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "signatures":
			for ref, sig := range c.Signatures {
				if ref.Path == "api.ts" && c.Scope.Files[ref.Path].Declarations[ref.Declaration].Name == "visit" {
					target := sig.Parameter(0).Symbol.Anchor
					if target.Path != "model.ts" || !target.IsDeclaration() || c.Scope.Files[target.Path].Declarations[target.Declaration].Name != "handle" {
						t.Fatalf("signature target: %+v", target)
					}
					parameter = c.Signatures[target].Parameter(0)
				}
			}
			if parameter.Parameter.Owner.Path != "model.ts" {
				t.Fatalf("missing symbolic parameter: %+v", parameter)
			}
			if _, ok := c.Values.Lookup(expected); ok {
				t.Fatal("callback inferred during signature binding")
			}
		case "inference":
			got := c.Values.Read(expected)
			if len(got) != 1 || !got[0].SameType(parameter) || len(c.Calls) != 0 {
				t.Fatalf("expected type: %+v, classified calls: %d", got, len(c.Calls))
			}
			selection := c.Selections[ir.SourceLocation{Path: "use.ts", Span: at("save")}]
			if len(selection.Members) != 1 || selection.Members[0].Path != "model.ts" {
				t.Fatalf("selection: %+v", selection)
			}
			return
		}
	}
	t.Fatal("inference pass missing")
}

// +case=Skipping a key in a Map entry demands only the value slot.
// +link=component://docs/analysis.md#迭代与位置投影
func TestIterationInputs(t *testing.T) {
	const src = `import type { Item } from "./model"
export function run(xs: Map<unknown, Item>) {
  for (const [, item] of xs.entries()) item.save()
}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": "export interface Item { save(): void }"})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		const application = "Map<unknown, Item>"
		start := strings.Index(src, application)
		slot := ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(application)}, Role: ir.TypeArgument}
		if _, ok := c.Values.Lookup(slot); ok {
			t.Fatal("read skipped map key")
		}
		slot.Slot = 1
		value, ok := c.Values.Lookup(slot)
		if !ok || len(value.Types) != 1 || value.Types[0].Symbol.Anchor.Path != "model.ts" {
			t.Fatalf("value slot: %+v", value)
		}
		start = strings.Index(src, "item]")
		item, ok := c.Values.Lookup(ir.DeclarationTypeKey("app.ts", ir.Span{Start: start, End: start + len("item")}))
		if !ok || !slices.Contains(item.Inputs, slot) {
			t.Fatalf("binding inputs: %+v", item.Inputs)
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=A call's expected result can specialize a nested callback before
// dispatch. The enclosing object, call and parameter have separate facts.
// +link=component://docs/analysis.md#上下文类型
func TestExpectedResultBeforeDispatch(t *testing.T) {
	const src = `import { Row, Spec, wrap } from "./api"
const cfg:Spec<Row> = { run: wrap(row => row.save()) }`
	const api = `export class Row { save():string {return ""} }
export interface Spec<T>{run:(item:T)=>string}
export function wrap<T>(fn:(item:T)=>string):(item:T)=>string {return fn}`
	c := startProgram(t, map[string]string{"app.ts": src, "api.ts": api})
	at := func(expr string) ir.ExpressionKey {
		start := strings.Index(src, expr)
		return ir.ExpectedTypeKey("app.ts", ir.Span{Start: start, End: start + len(expr)})
	}
	call := at("wrap(row => row.save())")
	object := at("{ run: wrap(row => row.save()) }")
	param := at("row")
	fn := at("row => row.save()")
	slot := call
	slot.Role = ir.TypeArgument
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		for _, edge := range [][2]ir.ExpressionKey{{call, object}, {slot, call}, {param, fn}, {param, slot}} {
			value, ok := c.Values.Lookup(edge[0])
			if !ok || len(value.Types) != 1 || !slices.Contains(value.Inputs, edge[1]) {
				t.Fatalf("missing dependency %+v -> %+v, inputs %+v", edge[0], edge[1], value.Inputs)
			}
		}
		arg := c.Values.Read(slot)[0]
		if arg.Symbol.Anchor.Path != "api.ts" || !arg.SameType(c.Values.Read(param)[0]) || len(c.Calls) != 0 {
			t.Fatalf("slot %+v, parameter %+v, calls %d", arg, c.Values.Read(param), len(c.Calls))
		}
		return
	}
	t.Fatal("missing inference pass")
}
