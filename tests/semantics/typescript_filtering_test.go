package semantics_test

import (
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Selecting a branch preserves its generic payload and the other
// intersection members through a cross-document chain.
// +link=component://docs/compiler/analysis.md#联合类型筛选
func TestTypeScriptUnionFiltering(t *testing.T) {
	const model = `export class Row { save() {} }
export class ErrorInfo { save() {} }`
	const api = `import { Row, ErrorInfo } from "../model/items"
export type { Row, ErrorInfo }
interface Meta { common: Row }
export type Result<T> = Meta & (
  | ({ status: "ok" } & T)
  | { status: "error"; error: ErrorInfo }
  | { status: "pending" }
)
export type Success<T> = Extract<Result<T>, {status:"ok"}>
export type Finished<T> = Exclude<Result<T>, {status:"pending" | "error"}>
export interface Item<K, V> { kind: K; value: V }
export type Choice = Item<"row",Row> | Item<"error",ErrorInfo>
export type Select<K> = Extract<Choice,{kind:K}>
export type ByKind<T,K> = T extends {kind:K} ? T : never
export type Wrapped<K,T> = T extends {kind:K} ? {selected:T} : never
export type ResultOf<T> = T extends "row" ? Row : ErrorInfo
export type Whole = Choice extends {kind:"row"} ? Row : ErrorInfo
export function load(): Success<{items:Row[]}> { throw 0 }
export function failure(): Extract<Result<{items:Row[]}>, {status:"error"}> { throw 0 }
export function isRow(x: Choice): x is Select<"row"> { return x.kind === "row" }`
	const head = `import {load, failure, isRow} from "../api/list"
import type {Row, ErrorInfo, Result, Success, Finished, Choice, Select, ByKind, Wrapped, ResultOf, Whole} from "../api/list"
export function run(raw:unknown, xs:Choice[]) {
`
	row, other := []string{"Row.save"}, []string{"ErrorInfo.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"written conditional", "const a = raw as ResultOf<'row'>; a.save()", row},
		{"false branch", "const a = raw as ResultOf<'other'>; a.save()", other},
		{"lazy branch", "type Test<T> = T extends string ? Row : Missing; const a = raw as Test<'row'>; a.save()", row},
		{"distributed", "const a = raw as ByKind<Choice,'row'>; a.value.save()", row},
		{"branch binding", "const a = raw as Wrapped<'row',Choice>; a.selected.value.save()", row},
		{"whole tuple", "type Test<T> = [T] extends [{kind:'row'}] ? Row : ErrorInfo; const a = raw as Test<Choice>; a.save()", other},
		{"overlapping tags", "type A = Choice & ({kind:'row'} | {kind:'error'}); const a = raw as Extract<A,{kind:'row'}>; a.value.save()", row},
		{"dependent target", "type Test<T> = T extends (T extends 'row' ? 'bad' : 'row') ? ErrorInfo : Row; const a = raw as Test<'row'|'bad'>; a.save()", row},
		{"nested conditional", "type Test<T> = T extends 'row' ? Row : T extends 'bad' ? ErrorInfo : never; const a = raw as Test<'bad'>; a.save()", other},
		{"non-distributed never", "type Test = never extends string ? Row : ErrorInfo; const a = raw as Test; a.save()", row},
		{"distributed never", "const a = raw as ResultOf<never>; a.save()", nil},
		{"empty intersection", "const a = raw as (Row & never) | ErrorInfo; a.save()", other},
		{"unbound branch", "function test<T>(item: Extract<T|{kind:'row',value:Row},{kind:'row'}>) { item.value.save() }", nil},
		{"whole union", "const a = raw as Whole; a.save()", other},
		{"never union", "const a = raw as Row | never; a.save()", row},
		{"never intersection", "const a = raw as Row & never; a.save()", nil},
		{"empty callback", "type Test = Extract<Choice,{kind:'none'}>; xs.find((x): x is Test => false)?.value.save()", nil},
		{"multi factor", "type A = Choice & ({region:'west'} | {region:'east'}); const a = raw as Extract<A,{kind:'row',region:'west'}>; a.value.save()", row},
		{"conflict", "type Bad = {tag:'x'} & {tag:'y'} & {value:ErrorInfo}; const a = raw as Bad|{value:Row}; a.value.save()", row},
		{"extract", "for (const item of load().items) item.save()", row},
		{"shared", "load().common.save()", row},
		{"other branch", "failure().error.save()", other},
		{"exclude", "const x = raw as Finished<{item:Row}>; x.item.save()", row},
		{"generic tag", "const x = raw as Select<'row'>; x.value.save()", row},
		{"generic tag reuse", "const x = raw as Select<'error'>; x.value.save()", other},
		{"callback predicate", "xs.filter(isRow)[0].value.save()", row},
		{"target union", "const x = raw as Extract<Choice,{kind:'row'}|{kind:'error'}>; x.value.save()", nil},
		{"guarded target union", "const x = raw as Extract<Choice,{kind:'row'}|{kind:'error'}>; if (x.kind === 'error') x.value.save()", other},
		{"nested", "const x = raw as Exclude<Extract<Choice,{kind:string}>,{kind:'error'}>; x.value.save()", row},
		{"unresolved callback target", "type Test = Extract<Choice,{kind:Missing}>; xs.find((x): x is Test => true)?.value.save()", nil},
		{"resolved callback target", "type Test = Extract<Choice,{kind:'row'}>; xs.find((x): x is Test => x.kind === 'row')?.value.save()", row},
		{"literal key", "type K = Exclude<'row'|'err','err'>; const x = raw as Pick<{row:Row,err:ErrorInfo},K>; x.row.save()", row},
		{"required field", "type A = {size:number, x:Row} | {x:ErrorInfo}; const a = raw as Extract<A,{size:number}>; a.x.save()", row},
		{"optional field", "type A = {size?:number, x:Row} | {size:number, x:ErrorInfo}; const a = raw as Exclude<A,{size:number}>; a.x.save()", row},
		{"broad tag", "type A = {k:'a'|'b', x:ErrorInfo} | {k:'a',x:Row}; const a = raw as Extract<A,{k:'a'}>; a.x.save()", row},
		{"unknown field", "type A = {k:Missing,x:ErrorInfo}|{k:'a',x:Row}; const a = raw as Extract<A,{k:'a'}>; a.x.save()", nil},
		{"optional target", "const a = raw as Exclude<Choice,{kind?:'row'}>; a.value.save()", other},
		{"optional target match", "const a = raw as Extract<Choice,{kind?:'row'}>; a.value.save()", row},
		{"empty", "const a = raw as Extract<Choice,{kind:'none'}>; a.value.save()", nil},
		{"recursive branch", "type Loop<T> = T extends string ? Loop<T> : Row; const x = raw as Loop<'row'>; x.save()", nil},
		{"cyclic", "type Loop = Extract<Choice,Loop>; const x = raw as Loop; x.value.save()", nil},
		{"shadowed exclude", "type Exclude<A,B> = {value:Row}; const x = raw as Exclude<Choice,{kind:'row'}>; x.value.save()", row},
		{"shadowed", "type Extract<A,B> = {value:ErrorInfo}; const x = raw as Extract<Choice,{kind:'row'}>; x.value.save()", other},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=The same inherited shape discriminates the callback input and
// the predicate's result. Unbound or open bases cannot prove absence.
// +link=component://docs/compiler/analysis.md#联合类型筛选
func TestTypeScriptInheritedPresence(t *testing.T) {
	const model = `export class Row { save() {return true} }
export class Other { save() {return true} }
export interface Tagged<K> { kind: K }
export interface Optional { size?: number }
export interface Sized { size: number }`
	const api = `import type {Row, Other, Tagged, Optional, Sized} from "../model/items"
export type {Row, Other, Tagged, Optional, Sized}
export interface Meta<K> extends Tagged<K> { label: string }
export type Entry = (Meta<"full"> & { size: number; value: Row }) | (Meta<"other"> & { value: Other })
export type Full = Extract<Entry, { size: number }>`
	const head = `import type {Row, Other, Tagged, Optional, Sized, Meta, Entry, Full} from "../api/list"
export function run(xs: Entry[], raw: unknown) {
`
	row, other := []string{"Row.save"}, []string{"Other.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"extract", "const x=raw as Full; x.value.save()", row},
		{"guard", "const x=raw as Entry; if ('size' in x) x.value.save()", row},
		{"callback", "xs.find((x): x is Full => 'size' in x && !!x.value.save())?.value.save()", []string{"Row.save", "Row.save"}},
		{"exclude", "const x=raw as Exclude<Entry, {size:number}>; x.value.save()", []string{"Other.save"}},
		{"diamond", "interface L extends Sized {}; interface R extends Sized {}; interface A extends L, R {value:Row}; const x=raw as A|{value:Other}; if ('size' in x) x.value.save()", row},
		{"merged", "interface B {name:string}; interface B {id:number}; interface A extends B {value:Other}; const x=raw as A|{size:number;value:Row}; if ('size' in x) x.value.save()", row},
		{"merged negative", "interface B {name:string}; interface B {id:number}; interface A extends B {value:Other}; const x=raw as A|{size:number;value:Row}; if (!('size' in x)) x.value.save()", other},
		{"inherited target", "interface Selected extends Sized {}; const x=raw as Extract<Entry,Selected>; x.value.save()", row},
		{"multiple", "interface A extends Tagged<'a'>, Sized {value:Row}; const x=raw as A|{value:Other}; if ('size' in x) x.value.save()", row},
		{"optional", "interface A extends Optional {value:Other}; const x=raw as A|{value:Row}; if (!('size' in x)) x.value.save()", nil},
		{"optional present", "interface A extends Optional {value:Other}; const x=raw as A|{value:Row}; if ('size' in x) x.value.save()", other},
		{"required", "interface A extends Sized {value:Other}; const x=raw as A|{value:Row}; if (!('size' in x)) x.value.save()", row},
		{"complete merged bases", "interface A extends Tagged<'a'> {value:Other}; interface A extends Sized {}; const x=raw as A|{value:Row}; if ('size' in x) x.value.save()", other},
		{"complete generic ancestor", "interface Base<T> extends Tagged<T> {}; interface A extends Base<'a'> {value:Other}; const x=raw as A|{size:number;value:Row}; if ('size' in x) x.value.save()", row},
		// +case=Recovery can hide a base that supplies size. Its absence cannot narrow the receiver.
		{"unresolved generic ancestor", "interface Base<T> extends Missing<T> {}; interface A extends Base<'a'> {value:Other}; const x=raw as A|{size:number;value:Row}; if ('size' in x) x.value.save()", nil},
		{"unresolved", "interface A extends Tagged<'a'>, Missing {value:Other}; const x=raw as A|{size:number;value:Row}; if ('size' in x) x.value.save()", nil},
		{"complete ancestor alias", "interface Base {id:number}; interface A extends Base {value:Other}; const x=raw as A|{size:number;value:Row}; const hasSize='size' in x; if (hasSize) x.value.save()", row},
		{"unresolved ancestor alias", "interface Base extends Missing {}; interface A extends Base {value:Other}; const x=raw as A|{size:number;value:Row}; const hasSize='size' in x; if (hasSize) x.value.save()", nil},
		{"negated alias chain", "interface Base extends Missing {}; interface A extends Base {value:Other}; const x=raw as A|{size:number;value:Row}; const absent=!('size' in x); const present=!absent; if (present) x.value.save()", nil},
		{"unresolved ancestor", "interface Base extends Missing {}; interface A extends Base {value:Other}; const x=raw as A|{size:number;value:Row}; if ('size' in x) x.value.save()", nil},
		{"unresolved merged base", "interface A extends Tagged<'a'> {value:Other}; interface A extends Missing {}; const x=raw as A|{size:number;value:Row}; if ('size' in x) x.value.save()", nil},
		{"open", "interface MapBase {[key:string]:unknown}; interface A extends MapBase {value:Other}; const x=raw as A|{size:number;value:Row}; if ('size' in x) x.value.save()", nil},
		{"cycle", "interface A extends B {value:Other}; interface B extends A {}; const x=raw as A|{size:number;value:Row}; if ('size' in x) x.value.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=Negating an optional field preserves independent reads and calls.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestOptionalFieldTruthiness(t *testing.T) {
	const model = `export interface Base {id:string}
export interface Choice {label:string}
export type Plan = Base & ({option?:never}|{option:Choice})
export interface Item {hint?:string; save():void}`
	const use = `import type {Plan} from "./model"
export function show(plan:Plan){if(!plan.option)return plan.id;return plan.option.label}
export function test(plan:Plan){return !!plan.option && plan.option.label}`
	checkMemberReads(t, model, use, "id", map[string]string{"return plan.id": "Base.id"}, cg.Constrained)
	checkMemberReads(t, model, use, "label", map[string]string{"return plan.option.label": "Choice.label", "&& plan.option.label": "Choice.label"}, cg.Constrained)
	checkModelCalls(t, model, "", `import type {Item} from "../model/items"
export function run(x:Item|undefined,flag:boolean){if(x && (!x.hint || flag)) x.save()}`, []string{"Item.save"})
}

// +case=An optional tag can rule out a nullish receiver without proving
// which of several object types supplied it. Later writes still count.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestOptionalReceiverGuards(t *testing.T) {
	const model = `export interface Item { kind?: "item"; name: string; save(): void }
export interface Other { kind?: "other"; name: string; save(): void }`
	const use = `import type {Item, Other} from "./model"
export function nested(box: { value?: Item }) {
  if (!box.value?.kind) return
  return box.value.name
}
export async function load(source: Promise<Item | null>) {
  const result = await source
  if (result?.kind) return result.name
}
export function variant(choice?: Item | Other) {
  if (choice?.kind === "item") return choice.name
}
export function replaced(item?: Item) {
  if (!item?.kind) return
  item = undefined
  return item.name
}`
	checkMemberReads(t, model, use, "name", map[string]string{
		"box.value.name": "Item.name",
		"result.name":    "Item.name",
	}, cg.Constrained)
	const head = `import type {Item, Other} from "../model/items"
export function run(item?: Item, choice?: Item | Other) {`
	checkModelCalls(t, model, "", head+`if (item?.kind) item.save()}`, []string{"Item.save"})
	checkModelCalls(t, model, "", head+`if (choice?.kind === "item") choice.save()}`, nil)
}

// +case=The required tag selects the variant before the callback checks
// an optional field. The second read still belongs to that same variant.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestCallbackVariantField(t *testing.T) {
	const model = `export interface Detail { kind: "detail"; note?: string }
export type Entry = Detail | { kind: "empty" }`
	const use = `import type {Entry} from "./model"
export function notes(entries: readonly Entry[]) {
  return entries.flatMap(entry => {
    if (entry.kind !== "detail") return [];
    return entry.note ? [entry.note] : [];
  });
}`
	checkMemberReads(t, model, use, "note", map[string]string{
		"return entry.note": "Detail.note",
		"[entry.note":       "Detail.note",
	}, cg.Constrained)
}

// +case=Reading a sibling after a discriminant check preserves the
// selected declaration. Optional fields alone cannot establish a call.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestExclusiveFieldReads(t *testing.T) {
	const model = `export interface Detail { kind: "detail"; note?: string; author?: string }
export type Entry = Detail | { kind: "empty" }
export interface Full { picture: { url: string }; title: string; save(): void }
export interface Empty { picture?: never; title: string }
export type Page = Full | Empty`
	const use = `import type {Entry, Page} from "./model"
export function label(book: { entry: Entry }) {
  const entry = book.entry
  if (entry.kind !== "detail") return
  if (entry.note) return entry.author
}
export function display(page: Page) {
  if (page.picture) {
    page.save()
    return page.title
  }
  const fallback = page.title
  return fallback
}`
	checkMemberReads(t, model, use, "author", map[string]string{"entry.author": "Detail.author"}, cg.Constrained)
	checkMemberReads(t, model, use, "title", map[string]string{"page.title": "Full.title", "fallback = page.title": "Empty.title"}, cg.Constrained)
	checkMemberReads(t, model, use, "save", nil, cg.Constrained)
}

// +case=Optional guards from a previous iteration do not apply to
// a fresh binding. Writes through aliases in this iteration still do.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestIterationFieldGuards(t *testing.T) {
	const model = `interface Item { label?: string }
export type Entry = Item & (
  { kind: "file"; path?: never } | { kind: "file"; path: string } | { kind: "other" }
)`
	const use = `import type { Entry } from "./model"
export function read(items: readonly Entry[]) {
  for (const entry of items) {
    if (entry.kind !== "file") continue
    const before = entry.label
    const alias = entry
    alias.kind = "other"
    const after = entry.label
    if (entry.path?.length) break
  }
}`
	checkMemberReads(t, model, use, "label", map[string]string{"before = entry.label": "Item.label"}, cg.Constrained)
}

// +case=A direct presence test can select a unique optional field after a
// sibling test. Open alternatives and tests of another key remain ambiguous.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestPresenceFieldAfterSibling(t *testing.T) {
	const model = `export interface Done { output: string }
export interface Failed { output?: string; reason?: string; detail?: string }
export interface Open { [key: string]: unknown }
export interface Numeric { "0": number; reason: string }`
	const use = `import type {Done, Failed, Open, Numeric} from "./model"
export function message(value: Done | Failed, stop: boolean) {
  if (value.output !== undefined && stop) return
  return "reason" in value ? value.reason : undefined
}
export function sibling(value: Done | Failed, stop: boolean) {
  if (value.output !== undefined && stop) return
  return "detail" in value ? value.reason : undefined
}
export function open(value: Failed | Open) {
  return "reason" in value ? value.reason : undefined
}
export function numeric(input: Numeric | readonly string[]) {
  return "0" in input ? input.reason : undefined
}`
	checkMemberReads(t, model, use, "reason", map[string]string{"value.reason": "Failed.reason"}, cg.Constrained)
}

// +case=A direct tag can select a field shared by all reaching union
// inputs. A foreign store or an intervening tag mutation invalidates it.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestReassignedUnionFields(t *testing.T) {
	const model = `export interface Draft { kind: "draft"; text: string; readonly locked: string }
export type Entry = Draft | { kind: "empty" }`
	const use = `import type { Entry } from "./model"
export function update(values: Entry[], change: boolean, unknown: any) {
  let entry = values[0]
  if (change) entry = values[1]
  if (entry.kind === "draft") {
    entry.text += "!"
    entry.text = 1
    entry.locked = "no"
    entry.kind = "empty"
    entry.text = "no"
  }
  let mixed = values[0]
  if (change) mixed = unknown
  if (mixed.kind === "draft") mixed.text = "no"
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "updates", []cg.Document{{Path: "model.ts", Content: []byte(model)}, {Path: "use.ts", Content: []byte(use)}}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		counts := map[cg.RelationKind]int{}
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Reads && edge.Kind != cg.Writes {
				continue
			}
			target, _ := g.Node(edge.Target)
			if target.Name != "text" && target.Name != "locked" {
				continue
			}
			if target.QualifiedName != "Draft.text" || edge.Location.Line != 6 || edge.Confidence != cg.Constrained {
				t.Errorf("%s: unexpected %s %s at %v", level, edge.Kind, target.QualifiedName, edge.Location)
			}
			counts[edge.Kind]++
		}
		if counts[cg.Reads] != 1 || counts[cg.Writes] != 1 {
			t.Errorf("%s: text uses %v", level, counts)
		}
	}
}

// +case=Only a unique base constructor can give a callback its input.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestSuperCallbackField(t *testing.T) {
	const model = `export interface Data { kind: "data"; payload: string }
export type Event = Data | {kind: "end"}`
	const use = `import type {Event} from "./model"
class Sink<T> { constructor(read: (event:T) => string) {} }
class Single extends Sink<Event> {
  constructor() { super(item => item.kind === "data" ? item.payload : "") }
}
class Multiple {
  constructor(read: (event:Event) => string)
  constructor(read: (event:Event) => string, mode: number)
  constructor(read: (event:Event) => string, mode?: number) {}
}
class Ambiguous extends Multiple {
  constructor() { super(other => other.kind === "data" ? other.payload : "") }
}`
	checkMemberReads(t, model, use, "payload", map[string]string{"item.payload": "Data.payload"}, cg.Constrained)
}
