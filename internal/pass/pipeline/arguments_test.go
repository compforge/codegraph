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

// +case=The inferred slot U depends on its default template and T at
// this call. An unused V is never requested, even with the same default.
// +link=component://docs/analysis.md#泛型默认实参
func TestDefaultTypeInputs(t *testing.T) {
	const src = `import { choose } from "./api"
export function use() { choose().save() }`
	c := startProgram(t, map[string]string{
		"app.ts": src,
		"api.ts": `import type { Item } from "./model"
export function choose<T=Item,U=T,V=Item>():U {throw 0}`,
		"model.ts": "export class Item { save() {} }",
	})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		start := strings.Index(src, "choose()")
		call := ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len("choose()")}, Role: ir.TypeArgument, Slot: 1}
		target := c.Callables[ir.SourceLocation{Path: call.Path, Span: ir.Span{Start: start, End: start + len("choose")}}].Targets
		if len(target) != 1 {
			t.Fatal(target)
		}
		u := c.Signatures[target[0].Ref].Result().Parameter
		if u.Slot != 1 || u.Owner.Path != "api.ts" {
			t.Fatal(u)
		}
		first := call
		first.Slot = 0
		arg, ok := c.Values.Lookup(call)
		if !ok || len(arg.Types) != 1 || arg.Types[0].Symbol.Anchor.Path != "model.ts" || !slices.Contains(arg.Inputs, u.DefaultKey()) || !slices.Contains(arg.Inputs, first) {
			t.Fatalf("argument dependencies: %+v", arg)
		}
		template := c.Values.Read(u.DefaultKey())
		if len(template) != 1 || template[0].Parameter != (ir.TypeParameter{Owner: u.Owner}) {
			t.Fatalf("specialized default: %+v", template)
		}
		unused := ir.TypeParameter{Owner: u.Owner, Slot: 2}
		if _, ok := c.Values.Lookup(unused.DefaultKey()); ok {
			t.Fatal("solved unused default")
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=The argument slot reads the sibling field, never the callback it supplies.
// +link=component://docs/analysis.md#泛型实参推导
func TestPropertyInferenceInputs(t *testing.T) {
	t.Run("inline", func(t *testing.T) {
		checkPropertyInferenceInputs(t, `export function choose<T>(o: {render: (x:T) => void; choices: readonly T[]}) {}`, false)
	})
	t.Run("interface", func(t *testing.T) {
		checkPropertyInferenceInputs(t, `import {Menu} from "./model"
export function choose<T>(o: Menu<T>) {}`, true)
	})
}

func checkPropertyInferenceInputs(t *testing.T, api string, named bool) {
	const call = `choose({render: x => x.save(), choices: rows})`
	const src = `import { choose } from "./api"
import { Item } from "./model"
export function use(rows: Item[]) { ` + call + ` }`
	c := startProgram(t, map[string]string{
		"app.ts": src,
		"api.ts": api,
		"model.ts": `export class Item { save() {} }
export interface Menu<V> {render: (x:V) => void; choices: readonly V[]}`,
	})
	site := func(text string) ir.ExpressionKey {
		start := strings.LastIndex(src, text)
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(text)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		targets := c.Callables[ir.SourceLocation{Path: "app.ts", Span: site("choose").Span}].Targets
		if len(targets) != 1 {
			t.Fatal(targets)
		}
		inputs := c.Signatures[targets[0].Ref].InferenceConstraints[0]
		if named {
			if len(inputs) != 1 || len(inputs[0].Path) != 1 || inputs[0].Path[0].Symbol.Anchor.Path != "model.ts" {
				t.Fatalf("expected the declared constructor: %+v", inputs)
			}
			step := inputs[0].Path[0]
			inputs = c.PropertyConstraints[step.Symbol][step.Slot]
		}
		if len(inputs) != 1 || len(inputs[0].Path) != 1 || inputs[0].Path[0].Property != "choices" || !slices.Equal(inputs[0].Layers, []ir.TypeLayer{ir.ArrayLayer}) {
			t.Fatalf("unexpected constraints: %+v", inputs)
		}
		slot := site(call)
		slot.Role = ir.TypeArgument
		arg, ok := c.Values.Lookup(slot)
		if !ok || len(arg.Types) != 1 || arg.Types[0].Symbol.Anchor.Path != "model.ts" || !slices.Contains(arg.Inputs, site("rows")) || slices.Contains(arg.Inputs, site("x => x.save()")) {
			t.Fatalf("unexpected slot: %+v", arg)
		}
		receiver := c.Values.Read(site("x"))
		if len(receiver) != 1 || !receiver[0].SameType(arg.Types[0]) || len(c.Calls) != 0 {
			t.Fatalf("receiver before dispatch: %+v", receiver)
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=An entry suffix keeps the original map slots lazy until indexed.
// +link=component://docs/analysis.md#解构与剩余绑定
func TestRestBindingInputs(t *testing.T) {
	const src = `import type { Item } from "./model"
export function run(xs: Map<unknown, Item>) {
  for (const [, ...tail] of xs.entries()) tail[0].save()
}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": "export interface Item { save(): void }"})
	span := func(text string) ir.Span {
		start := strings.Index(src, text)
		return ir.Span{Start: start, End: start + len(text)}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		tail := c.Values.Read(ir.DeclarationTypeKey("app.ts", span("tail")))
		if len(tail) != 1 || tail[0].TupleView == nil || tail[0].TupleView.Start != 1 {
			t.Fatalf("expected a lazy suffix: %+v", tail)
		}
		slot := ir.ExpressionKey{Path: "app.ts", Span: span("Map<unknown, Item>"), Role: ir.TypeArgument}
		if _, ok := c.Values.Lookup(slot); ok {
			t.Fatal("read skipped map key")
		}
		slot.Slot = 1
		item, ok := c.Values.Lookup(ir.ExpressionKey{Path: "app.ts", Span: span("tail[0]")})
		if !ok || len(item.Types) != 1 || item.Types[0].Symbol.Anchor.Path != "model.ts" || !slices.Contains(item.Inputs, slot) {
			t.Fatalf("indexed suffix: %+v", item)
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=Awaiting a collection does not demand its siblings or change the
// input tuple. The binding depends on the original promise at slot one.
// +link=component://docs/analysis.md#迭代与位置投影
func TestCollectionSlotInputs(t *testing.T) {
	const src = `import type { Item } from "./model"
export async function run(pending:Promise<Item>) {
  const [, item] = await Promise.all([missing, pending])
  item.save()
}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": "export interface Item {save():void}"})
	key := func(text string) ir.ExpressionKey {
		start := strings.Index(src, text)
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(text)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		slot := key("[missing, pending]")
		slot.Role = ir.TypeArgument
		if _, ok := c.Values.Lookup(slot); ok {
			t.Fatal("solved skipped sibling")
		}
		slot.Slot = 1
		source := c.Values.Read(slot)
		if len(source) != 1 || !slices.Equal(source[0].Layers, []ir.TypeLayer{ir.PromiseLayer}) {
			t.Fatalf("input slot: %+v", source)
		}
		item, ok := c.Values.Lookup(ir.DeclarationTypeKey("app.ts", key("item").Span))
		if !ok || len(item.Types) != 1 || len(item.Types[0].Layers) != 0 || item.Types[0].Symbol.Anchor.Path != "model.ts" || !slices.Contains(item.Inputs, slot) || len(c.Calls) != 0 {
			t.Fatalf("binding before dispatch: %+v", item)
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=Nested construction reads just the demanded value slot before call classification.
// +link=component://docs/analysis.md#泛型实参推导
func TestConstructorArgumentsBeforeDispatch(t *testing.T) {
	const src = `import { Box } from "./api"
class Item { save() {} }
export function run(item: Item, key: unknown) {
  new Box(new Map([[key, item]])).value.get(key)?.save()
}`
	c := startProgram(t, map[string]string{"app.ts": src, "api.ts": "export class Box<T> { constructor(public value:T) {} }"})
	argument := func(expr string, slot int) ir.ExpressionKey {
		start := strings.Index(src, expr)
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(expr)}, Role: ir.TypeArgument, Slot: slot}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		box := argument("new Box(new Map([[key, item]]))", 0)
		key := argument("new Map([[key, item]])", 0)
		value := argument("new Map([[key, item]])", 1)
		if got := c.Values.Read(box); len(got) != 1 || got[0].Application.Span != key.Span {
			t.Fatalf("class argument: %+v", got)
		}
		if got := c.Values.Read(value); len(got) != 1 || got[0].Symbol.Anchor.Path != "app.ts" || got[0].Confidence != ir.Constrained {
			t.Fatalf("value argument: %+v", got)
		}
		if _, ok := c.Values.Lookup(key); ok || len(c.Calls) != 0 {
			t.Fatalf("key demanded: %t, classified calls: %d", ok, len(c.Calls))
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=An array element, a property and a callback result form one
// projection path. Reading the result must not introduce a callback call.
// +link=component://docs/analysis.md#泛型实参推导
func TestNestedCallbackProjection(t *testing.T) {
	const call = `collect([{load:async ()=>[new Row()]}])`
	const src = `import {collect} from "./api"
import {Row} from "./model"
export async function use(){ (await ` + call + `)[0].save() }`
	c := startProgram(t, map[string]string{
		"app.ts": src, "model.ts": "export class Row { save(){} }",
		"api.ts": "export function collect<T>(jobs: readonly {load:()=>Promise<T[]>}[]): Promise<T[]> {throw 0}",
	})
	site := func(text string) ir.Span {
		start := strings.LastIndex(src, text)
		return ir.Span{Start: start, End: start + len(text)}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "inference":
			targets := c.Callables[ir.SourceLocation{Path: "app.ts", Span: site("collect")}].Targets
			if len(targets) != 1 {
				t.Fatal(targets)
			}
			cs := c.Signatures[targets[0].Ref].InferenceConstraints[0]
			if len(cs) != 1 || len(cs[0].Path) != 2 {
				t.Fatalf("constraints: %+v", cs)
			}
			field, result := cs[0].Path[0], cs[0].Path[1]
			if !slices.Equal(field.Layers, []ir.TypeLayer{ir.ArrayLayer}) || field.Property != "load" ||
				result.Signature != ir.ReturnType || !slices.Equal(cs[0].Layers, []ir.TypeLayer{ir.PromiseLayer, ir.ArrayLayer}) {
				t.Fatalf("projection: %+v", cs[0])
			}
			arg, ok := c.Values.Lookup(ir.ExpressionKey{Path: "app.ts", Span: site(call), Role: ir.TypeArgument})
			if !ok || len(arg.Types) != 1 || arg.Types[0].Symbol.Anchor.Path != "model.ts" || !slices.Contains(arg.Inputs, ir.ResultKey("app.ts", site("load"))) || len(c.Calls) != 0 {
				t.Fatalf("slot: %+v, classified calls: %d", arg, len(c.Calls))
			}
		case "calls":
			if calls := c.Calls["app.ts"]; len(calls) != 3 {
				t.Fatalf("expected only collect, Row and save, got %+v", calls)
			}
			return
		}
	}
	t.Fatal("missing calls pass")
}

// +case=The index result depends on both operands. The dictionary supplies a
// nullable candidate without manufacturing a type for the imported key.
// +link=component://docs/analysis.md#索引签名
func TestOpaqueIndexInputs(t *testing.T) {
	const src = `import { key } from "external-sdk"
import type { Row } from "./model"
export function run(rows: Record<string, Row>) { const item = rows[key]; item?.save() }`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": "export class Row { save() {} }"})
	site := func(text string) ir.ExpressionKey {
		start := strings.LastIndex(src, text)
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(text)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		value, ok := c.Values.Lookup(site("rows[key]"))
		if !ok || len(value.Types) != 1 || !slices.Contains(value.Inputs, site("key")) || !slices.Contains(value.Inputs, site("rows")) {
			t.Fatalf("index inputs: %+v", value)
		}
		got := value.Types[0]
		if got.Symbol.Anchor.Path != "model.ts" || got.Confidence != ir.Constrained || !got.Nullable {
			t.Fatalf("index result: %+v", got)
		}
		if key := c.Values.Read(site("key")); len(key) != 0 {
			t.Fatalf("invented key type: %+v", key)
		}
	}
}
