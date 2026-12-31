package pipeline

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

func checkNoSignatures(t *testing.T, g *ir.Graph) {
	t.Helper()
	for ref, n := range g.Index.Nodes {
		if n.Signature() != nil {
			t.Fatalf("unexpected signature on %v", ref)
		}
	}
}

func declaredSignature(t *testing.T, g *ir.Graph, path, name string) *ir.Signature {
	t.Helper()
	for i, d := range g.Scope.Files[path].Declarations {
		if d.Name == name {
			if sig := g.Index.Nodes[ir.DeclarationRef(path, i)].Signature(); sig != nil {
				return sig
			}
		}
	}
	t.Fatalf("missing signature for %s#%s", path, name)
	return nil
}

// +case=The checker selects a member of the inferred generic result before dispatch.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func TestTypeArgumentBeforeDispatch(t *testing.T) {
	const src = `import { id } from "./api"
class Item { save() {} }
class Draft { save() {} }
export function run(item: Item, draft: Draft) { id(item).save(); id(draft).save() }`
	c := startProgram(t, map[string]string{"app.ts": src, "api.ts": "export function id<T>(x: T): T { return x }"})
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		if len(c.Calls) != 0 {
			t.Fatal("calls bound before inference")
		}
		for _, tc := range []struct{ call, owner string }{{"id(item)", "Item"}, {"id(draft)", "Draft"}} {
			start := strings.Index(src, tc.call)
			targets := c.Resolution.Names[ir.SourceLocation{Path: "app.ts", Span: ir.Span{Start: start, End: start + 2}}].Targets
			if len(targets) != 1 || targets[0].Path != "api.ts" {
				t.Fatalf("expected imported callee for %s, got %+v", tc.call, targets)
			}
			checkSourceMember(t, c, "app.ts", start+len(tc.call)+1, "app.ts", tc.owner, "save")
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=Only a demanded receiver follows the chain U -> T -> Entity.
// +link=component://docs/compiler/analysis.md#泛型上界与成员查找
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
		sig := declaredSignature(t, c.Graph, "api.ts", "keep")
		if len(sig.Parameters) != 1 || sig.Parameter(0).Parameter != u || len(sig.Results) != 1 || sig.Result(0).Parameter != u {
			t.Fatalf("lost symbolic signature: %+v", sig)
		}
		return
	}
	t.Fatal("missing inference pass")
}

// +case=The signature can point forward to another document. A callback
// consumes the referenced parameter before any calls are published.
// +link=component://docs/compiler/analysis.md#上下文类型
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
	var queried ir.Ref
	var stages []string
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "signatures":
			t.Fatal("unexpected eager signature pass")
		case "names":
			checkNoSignatures(t, c.Graph)
			if _, ok := c.Values.Lookup(expected); ok || len(c.Calls) != 0 {
				t.Fatal("premature query evaluation")
			}
		case "inference":
			sig := declaredSignature(t, c.Graph, "api.ts", "visit")
			queried = sig.Parameter(0).Symbol.Anchor
			if queried.Path != "model.ts" || !queried.IsDeclaration() || c.Index.Nodes[queried].Name != "handle" || c.Index.Nodes[queried].Signature() == nil {
				t.Fatalf("signature target: %+v", queried)
			}
			parameter = c.Index.Nodes[queried].Signature().Parameter(0)
			if parameter.Parameter.Owner.Path != "model.ts" {
				t.Fatalf("missing symbolic parameter: %+v", parameter)
			}
			start := strings.Index(string(c.Scope.Files["api.ts"].Source), "typeof handle")
			query := ir.ExpressionKey{Path: "api.ts", Span: ir.Span{Start: start, End: start + len("typeof handle")}}
			callback := ir.ExpectedTypeKey("use.ts", at("row => row.save()"))
			context, _ := c.Values.Lookup(callback)
			input, _ := c.Values.Lookup(expected)
			if ts := c.Values.Read(query); len(ts) != 1 || ts[0].Symbol.Anchor != queried || !slices.Contains(context.Inputs, query) || !slices.Contains(input.Inputs, callback) {
				t.Fatalf("query %v, callback inputs %v, parameter inputs %v", ts, context.Inputs, input.Inputs)
			}
			got := c.Values.Read(expected)
			if len(got) != 1 || !got[0].SameType(parameter) || len(c.Calls) != 0 {
				t.Fatalf("expected type: %+v, classified calls: %d", got, len(c.Calls))
			}
			selection := c.Selections[ir.SourceLocation{Path: "use.ts", Span: at("save")}]
			if len(selection.Members) != 1 || selection.Members[0].Path != "model.ts" {
				t.Fatalf("selection: %+v", selection)
			}
		case "dispatch":
			if len(c.Calls["use.ts"]) == 0 {
				t.Fatal("missing runtime calls")
			}
			for _, sites := range c.Calls {
				for _, site := range sites {
					for _, proof := range site.Targets {
						if proof.Target == queried {
							t.Fatal("type query dispatched", proof)
						}
					}
				}
			}
		default:
			continue
		}
		stages = append(stages, step.name)
	}
	if !slices.Equal(stages, []string{"names", "inference", "dispatch"}) {
		t.Fatal(stages)
	}
}

// +case=Skipping a key in a Map entry demands only the value slot.
// +link=component://docs/compiler/analysis.md#迭代与位置投影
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
// +link=component://docs/compiler/analysis.md#上下文类型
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

// +case=The checker follows U's default through T to the imported class.
// +link=component://docs/compiler/analysis.md#泛型默认实参
func TestDefaultTypeInputs(t *testing.T) {
	const src = `import { choose } from "./api"
export function use() { choose().save() }`
	checkSelections(t, map[string]string{
		"app.ts": src,
		"api.ts": `import type { Item } from "./model"
export function choose<T=Item,U=T,V=Item>():U {throw 0}`,
		"model.ts": "export class Item { save() {} }",
	}, func(c *compilation) {
		checkSourceMember(t, c, "app.ts", strings.Index(src, "save"), "model.ts", "Item", "save")
	})
}

// +case=The checker infers the callback parameter from a sibling field.
// +link=component://docs/compiler/analysis.md#泛型实参推导
func TestPropertyInferenceInputs(t *testing.T) {
	t.Run("inline", func(t *testing.T) {
		checkPropertyInferenceInputs(t, `export function choose<T>(o: {render: (x:T) => void; choices: readonly T[]}) {}`)
	})
	t.Run("interface", func(t *testing.T) {
		checkPropertyInferenceInputs(t, `import {Menu} from "./model"
export function choose<T>(o: Menu<T>) {}`)
	})
}

func checkPropertyInferenceInputs(t *testing.T, api string) {
	const call = `choose({render: x => x.save(), choices: rows})`
	const src = `import { choose } from "./api"
import { Item } from "./model"
export function use(rows: Item[]) { ` + call + ` }`
	checkSelections(t, map[string]string{
		"app.ts": src, "api.ts": api,
		"model.ts": `export class Item { save() {} }
export interface Menu<V> {render: (x:V) => void; choices: readonly V[]}`,
	}, func(c *compilation) {
		checkSourceMember(t, c, "app.ts", strings.Index(src, "save"), "model.ts", "Item", "save")
	})
}

// +case=An entry suffix keeps the original map slots lazy until indexed.
// +link=component://docs/compiler/analysis.md#解构与剩余绑定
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
// +link=component://docs/compiler/analysis.md#迭代与位置投影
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
// +link=component://docs/compiler/analysis.md#泛型实参推导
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

// +case=The checker resolves the callback result through an array of objects.
// Reading the result must not introduce a callback call.
// +link=component://docs/compiler/analysis.md#泛型实参推导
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
			if len(c.Calls) != 0 {
				t.Fatal("premature calls")
			}
			checkSourceMember(t, c, "app.ts", site("save").Start, "model.ts", "Row", "save")
		case "calls":
			if calls := c.Calls["app.ts"]; len(calls) != 3 {
				t.Fatalf("expected only collect, Row and save, got %+v", calls)
			}
			for call, expr := range c.CandidateCalls(c.Scope.Files["app.ts"]) {
				if expr.NameSpan == site("collect") && len(call.Targets) == 1 && call.Targets[0].Target.Path == "api.ts" && c.Index.Nodes[call.Targets[0].Target].Name == "collect" {
					return
				}
			}
			t.Fatal("missing call to collect")
		}
	}
	t.Fatal("missing calls pass")
}

// +case=The index result depends on both operands. The dictionary supplies a
// nullable candidate without manufacturing a type for the imported key.
// +link=component://docs/compiler/analysis.md#索引签名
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

func checkedApplication(t *testing.T, c *compilation, path string, index int) (ir.SourceLocation, ir.CheckedApplication) {
	t.Helper()
	site := c.Calls[path][index]
	at := ir.SourceLocation{Path: path, Span: c.Scope.Files[path].Calls[site.Ordinal].Span}
	app, ok := c.Resolution.Inputs.Checked.Applications[at]
	if !ok {
		t.Fatalf("missing application at %v", at)
	}
	return at, app
}

// +case=The SDK selects the contract before dispatch. A literal injection
// specializes only its own parameter, and callbacks need a checked call.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoSDKGenericArgumentEvidence(t *testing.T) {
	c := startProgram(t, map[string]string{
		"api.go": `package p
		type Sink[T any] interface{Send(T)}
		func Pair[T any](a,b Sink[T], v T){ b.Send(v) }
		func Apply[F ~func()](f F){ f() }
		func Invalid[F any](f F){ f() }`,
		"use.go": `package p
		type A struct{}; func (A)Send(int){}
		type B struct{}; func (B)Send(int){}
		func Run(){}
		func Boot(){Pair[int](A{}, B{}, 0); Apply(Run); Invalid(Run)}`,
	})
	var injection ir.SourceLocation
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "arguments":
			at, app := checkedApplication(t, c, "use.go", 0)
			injection = at
			args := app.Slots
			targets := c.Calls["use.go"][0].Targets
			if len(args) != 2 || args[0].Slot != 0 || args[1].Slot != 1 || len(targets) != 1 || c.Index.Nodes[targets[0].Target].Name != "Pair" {
				t.Fatal(args, targets)
			}
			_, call := checkedApplication(t, c, "api.go", 0)
			if len(call.Receivers) != 1 ||
				args[0].ParameterInstance == 0 || args[0].ParameterInstance != args[1].ParameterInstance ||
				args[0].OpenParameterType == 0 || args[0].OpenParameterType != args[1].OpenParameterType ||
				args[0].ParameterOrigin == args[1].ParameterOrigin {
				t.Fatal(args, call.Receivers)
			}
			recv := call.Receivers[0]
			if recv.Instance != args[1].OpenParameterType || recv.ParameterOrigin != args[1].ParameterOrigin || len(c.Resolution.Inputs.Checked.MethodSets[args[1].MethodSet]) != 1 {
				t.Fatal(args, recv)
			}
			calls := c.Calls["api.go"]
			if len(calls) != 3 || len(calls[0].Targets) != 1 || calls[0].Targets[0].Confidence != ir.Constrained || len(calls[1].Targets) != 0 {
				t.Fatal(calls)
			}
		case "interface dispatch":
			calls := c.Calls["api.go"]
			if len(calls[0].Targets) != 2 || len(calls[1].Targets) != 0 {
				t.Fatal(calls)
			}
		case "callback dispatch":
			calls := c.Calls["api.go"]
			if len(calls[0].Targets) != 2 || len(calls[1].Targets) != 1 || len(calls[2].Targets) != 0 || calls[2].Unbound != ir.DisallowedCallee || calls[2].TargetGap() != "" {
				t.Fatal(calls)
			}
			if p := calls[0].Targets[1]; p.Basis != "interface_argument" || p.Location == nil || *p.Location != injection || c.Index.Nodes[p.Target].QualifiedName != "B.Send" {
				t.Fatal(p, c.Index.Nodes[p.Target])
			}
			if p := calls[1].Targets[0]; p.Basis != "callable_argument" || p.Confidence != ir.Speculative || c.Index.Nodes[p.Target].Name != "Run" {
				t.Fatal(p)
			}
		case "discover uses":
			for _, u := range c.Uses["api.go"] {
				if u.Form == pkg.Calls && u.Ordinal == 2 {
					findings := slices.Collect(c.Findings())
					if u.Status != pkg.StatusDynamic || u.FindingID == 0 || findings[u.FindingID-1].Code != "dynamic_call" {
						t.Fatal(u, findings)
					}
					return
				}
			}
			t.Fatal("missing rejected application")
		}
	}
	t.Fatal("missing dispatch")
}

// +case=Repeated pointer literals share a checked method set. Conversions
// occupy syntax ordinals but no slots in the classified call table.
// +link=component://docs/compiler/analysis.md#接口实参分派
func TestGoInterfaceDispatchInputs(t *testing.T) {
	c := startProgram(t, map[string]string{
		"api.go": `package p
type Sink[T any] interface { Send(T) }
func Accept[T any](s Sink[T]) {}
type ID int
func Poll(s Sink[int]) { _ = ID(0); send := s.Send; send(1) }`,
		"impl.go": `package p
type Client[T any] struct{}
func (*Client[T])Send(T){}
type Alias = int
func Setup(){ Accept[int](&Client[int]{}); Accept[Alias](&Client[Alias]{}); Accept[string](&Client[string]{}) }`,
	})
	var injection ir.SourceLocation
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "arguments":
			var args []ir.InterfaceSlot
			for i := range 3 {
				at, app := checkedApplication(t, c, "impl.go", i)
				if i == 0 {
					injection = at
				}
				if len(app.Slots) != 1 || len(c.Resolution.Inputs.Checked.MethodSets[app.Slots[0].MethodSet]) != 1 {
					t.Fatal(app)
				}
				args = append(args, app.Slots[0])
			}
			if args[0].ParameterInstance != args[1].ParameterInstance || args[0].ParameterInstance == args[2].ParameterInstance || args[0].MethodSet != args[1].MethodSet {
				t.Fatal(args)
			}
			_, call := checkedApplication(t, c, "api.go", 0)
			if len(c.Calls["api.go"]) != 1 || c.Calls["api.go"][0].Ordinal != 1 || len(call.Receivers) != 1 || call.Receivers[0].Instance != args[0].ParameterInstance {
				t.Fatal(call, c.Calls["api.go"])
			}
			// Only the classified site's syntax ordinal and checked operands are needed.
			c.Selections = nil
			c.Bindings = nil
		case "interface dispatch":
			site := &c.Calls["api.go"][0]
			proofs := site.Targets
			if site.TargetGap() != "" || site.Level != graph.O2 || len(proofs) != 2 || proofs[1].Location == nil || *proofs[1].Location != injection || proofs[1].Confidence != ir.Speculative {
				t.Fatal(proofs)
			}
			return
		}
	}
	t.Fatal("missing interface dispatch")
}

// +case=Method candidates can exhaust the allowance while argument slots
// still fit. Stop projection before building the remaining specializations.
// +link=component://docs/compiler/analysis.md#接口实参分派
func TestGoInterfaceProjectionBudget(t *testing.T) {
	c := startProgram(t, map[string]string{
		"api.go": `package p
type Port[T any] interface { Open(); Close() }
func Accept[T any](p Port[T], f func()) { f() }`,
		"impl.go": `package p
type Worker struct{}
func (Worker) Open() {}
func (Worker) Close() {}
func Run() {}
func Boot(){ Accept[int](Worker{}, Run); Accept[string](Worker{}, Run); Accept[bool](Worker{}, Run) }`,
	})
	for _, step := range c.passes() {
		if step.name == "interface dispatch" {
			var limit *ir.LimitError
			if err := step.run(t.Context()); !errors.As(err, &limit) || limit.Resource != "Evidence" {
				t.Fatalf("expected evidence limit during interface dispatch, got %v", err)
			}
			return
		}
		if step.name != "arguments" {
			if err := step.run(t.Context()); err != nil {
				t.Fatal(step.name, err)
			}
			continue
		}
		// Three callback bindings leave room for three method candidates.
		// The second specialization would need a fourth.
		remaining := c.Remaining(c.limits.Evidence - c.Index.EvidenceCount)
		c.limits.Evidence -= remaining - 6
		if err := step.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if left := c.Remaining(c.limits.Evidence - c.Index.EvidenceCount); left != 3 {
			t.Fatalf("remaining evidence = %d, want 3", left)
		}
	}
	t.Fatal("missing interface dispatch")
}
