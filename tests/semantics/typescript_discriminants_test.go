package semantics_test

import (
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Only a closed instantiated tag can eliminate a union branch.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestTypeScriptGenericDiscriminants(t *testing.T) {
	const model = `export class A { save() {} }
export type Success = "ok" | "ready"
export interface Tag<K> { kind: K }
export interface Base<V, K> extends Tag<K> { data: V }`
	const api = `import type { A, Tag, Base, Success } from "../model/items"
type Identity<T> = T
interface Ok extends Tag<"ok"> { row: A }
interface Err extends Tag<"err"> { reason: string }
interface Ready extends Base<number, Identity<Success>> { row: A }
interface Failed extends Base<string, "err"> { reason: string }
interface Optional<K> { kind?: K }
interface Left extends Tag<"err"> {}
interface Right extends Tag<"ok"> {}
interface Conflict extends Left, Right {}
type Recursive = Recursive
type Maybe<T> = T | null
export type Event = `
	const use = `import type {Event} from "../api/list"
export function run(e: Event) { if (e.kind !== "err") e.row.save() }`
	for _, tc := range []struct {
		name, union string
		want        bool
	}{
		{"direct", `{kind:"ok";row:A} | {kind:"err"}`, true},
		{"generic", `(Tag<"ok"> & {row:A}) | Tag<"err">`, true},
		{"inherited", `Ok | Err`, true},
		{"multi-hop", `Ready | Failed`, true},
		{"open", `Ok | Tag<string>`, false},
		{"partial union", `Ok | Tag<"err" | string>`, false},
		{"nullable", `Ok | Tag<"err" | undefined>`, false},
		{"optional", `Ok | Optional<"err">`, false},
		{"required", `Ok | Required<Optional<"err">>`, true},
		{"nullable alias", `Ok | Tag<Maybe<"err">>`, false},
		{"recursive alias", `Ok | Tag<Recursive>`, false},
		{"missing argument", `Ok | Tag`, false},
		{"conflicting paths", `Ok | Conflict`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want []string
			if tc.want {
				want = []string{"A.save"}
			}
			checkModelCalls(t, model, api+tc.union, use, want)
		})
	}
}

// +case=Each inherited property and method consumes its own base arguments.
// +link=component://docs/compiler/analysis.md#泛型实例化
func TestTypeScriptInheritedSubstitution(t *testing.T) {
	checkModelCalls(t, `export class A { save() {} }
export class Box<T> { row: T; get(): T { return this.row } }`, `import { Box, A } from "../model/items"
class Pair<T,U> extends Box<U> {}
export class Rows extends Pair<number,A> {}`, `import type { Rows } from "../api/list"
export function run(r: Rows) { r.row.save(); r.get().save() }`, []string{"A.save", "A.save"})
}

// +case=Two comparisons narrow the positive branch to A. The checker
// retains A | B on the negative branch when both tags belong to one
// instance, but leaves only B when each tag has its own instance.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestTypeScriptDiscriminantInstances(t *testing.T) {
	const model = `export class A { onlyA() {} }
export class B { save() {} }
export type Keys = "one" | "two"
export interface Entry<K, V> { kind: K; row: V }`
	const api = `import type { A, B, Keys, Entry } from "../model/items"
interface Item<V, K> extends Entry<K, V> {}
export type Flags = Entry<true, A> | Entry<false, B>
export type Codes = Entry<1, A> | Entry<2, B>
export type Items = `
	const use = `import type { Items, Flags, Codes } from "../api/list"
export function run(x: Items, y: Flags, z: Codes) {
    if (x.kind === "one" || x.kind === "two") x.row.onlyA()
    else x.row.save()
    if (y.kind) y.row.onlyA()
    else y.row.save()
    if (z.kind === 1) z.row.onlyA()
    else z.row.save()
}`
	checkModelCalls(t, model, api+`Item<A, Keys> | Item<B, "three">`, use,
		[]string{"A.onlyA", "A.onlyA", "A.onlyA", "B.save", "B.save"})
	checkModelCalls(t, model, api+`Item<A, "one"> | Item<A, "two"> | Item<B, "three">`, use,
		[]string{"A.onlyA", "A.onlyA", "A.onlyA", "B.save", "B.save", "B.save"})
}

// +case=The switch selector is tested before specializing the receiver.
// Fallthrough and return summaries both contribute cross-document evidence.
// +link=component://docs/compiler/analysis.md#结构化控制流
func TestTypeScriptSwitchResults(t *testing.T) {
	checkModelCalls(t, `export class A { save() {} }
export interface Tag<K> { kind: K }`, `import { A, Tag } from "../model/items"
interface Base<T> extends Tag<T> {}
interface Success extends Base<"ok" | "ready"> { row: A }
interface Failure extends Base<"error"> { message: string }
export type Result = Success | Failure
export function read(x: Result) {
    switch(x.kind) {
        case "ok":
        case "ready": return x.row
        default: throw new Error(x.message)
    }
}`, `import { Result, read } from "../api/list"
export function run(x: Result) {
    switch (x.kind) {
        case "error": break
        default: x.row.save()
    }
    read(x).save()
}`, []string{"A.save", "A.save"})
}

// +case=Resolve a named tag at its own binding site. Comparisons use the
// initialized value, so duplicate values cannot distinguish two variants.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestTypeScriptEnumDiscriminant(t *testing.T) {
	const model = `export class A { save() {} }
export enum Kind { First="a", Second="b", Third="c", Same="a", Unknown=compute() }`
	const api = `import type { A, Kind } from "../model/items"
export { Kind } from "../model/items"
export type Event<T> = {meta:T} & ({kind: Kind.First|Kind.Second; row: A} | {kind: Kind.Third})`
	const head = `import {Kind as K, type Event} from "../api/list"
import type { Kind as TypeOnly } from "../model/items"
export function use(e: Event<unknown>) { `
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"switch", "switch(e.kind){case K.Third: return; case K.First: case K.Second: e.row.save()}", true},
		{"equality", "if(e.kind === K.First) e.row.save()", true},
		{"exclude", "if(e.kind !== K.Third) e.row.save()", true},
		{"type only", "if(e.kind === TypeOnly.First) e.row.save()", false},
		{"same value", "if(e.kind === K.Same) e.row.save()", true},
		{"unresolved", "if(e.kind === K.Unknown) e.row.save()", false},
		{"shadow", "const K={First:'c'}; if(e.kind === K.First) e.row.save()", false},
		{"default", "switch(e.kind){case K.Third: break; default: e.row.save()}", true},
		{"mixed", "switch(e.kind){case 'c': return; case K.First: e.row.save()}", true},
		{"getter", "switch(e.kind){case obj.tag: break; case K.First: e.row.save()}", false},
		{"computed case", "switch(e.kind){case mutate(e): break; case K.First: e.row.save()}", false},
		{"fallthrough", "switch(e.kind){case K.Third: case K.First: e.row.save()}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want []string
			if tc.want {
				want = []string{"A.save"}
			}
			checkModelCalls(t, model, api, head+tc.body+"}", want)
		})
	}
}

// +case=A filtered tag must be evaluated before testing a nested
// receiver. Unknown or optional alternatives cannot be eliminated.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestTypeScriptFilteredDiscriminant(t *testing.T) {
	const model = `export class A { save() {} }
export type Modes = "read" | "write" | "append"`
	const head = `import type { A, Modes } from "../model/items"
type WithoutRead<T> = Exclude<T, "read">
export interface State { plan: {mode:Extract<Modes,"read">; row:A} | `
	const use = `import type {State} from "../api/list"
export function run(state:State) { if(state.plan.mode==="read") state.plan.row.save() }`
	for _, tc := range []struct {
		name, other string
		want        bool
	}{
		{"extract", `{mode:Extract<Modes,"write"|"append">}`, true},
		{"exclude", `{mode:Exclude<Modes,"read">}`, true},
		{"generic alias", `{mode:WithoutRead<Modes>}`, true},
		{"overlap", `{mode:Exclude<Modes,"write">}`, false},
		{"optional", `{mode?:WithoutRead<Modes>}`, false},
		{"unresolved", `{mode:Extract<Missing,"write">}`, false},
		{"open", `{mode:Exclude<string,"read">}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want []string
			if tc.want {
				want = []string{"A.save"}
			}
			checkModelCalls(t, model, head+tc.other+"}", use, want)
		})
	}
}

// +case=An object assignment can select a declared variant. Only a
// surviving, known tag reaches the read, including after a branch join.
// +link=component://docs/frontend/typescript.md#联合类型的条件收窄
func TestTypeScriptObjectDiscriminant(t *testing.T) {
	const model = `export class A { save() {} }
export enum Kind { Ready = "ready" }`
	const api = `import type { A } from "../model/items"
export type Event = {kind:"ready"; row:A; note?:string} | {kind:"empty"}`
	const head = `import type { Event } from "../api/list"
import { A, Kind } from "../model/items"
export function run(row:A, other:Event, flag:boolean) { `
	const init = `let e:Event={kind:"ready",row}; `
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"direct", init, true},
		{"enum", `const e:Event={kind:Kind.Ready,row};`, true},
		{"explicit after spread", `const e:Event=({...other,'kind':"ready",row});`, true},
		{"spread after tag", `const e:Event={kind:"ready",row,...other};`, false},
		{"computed key", `const e:Event={kind:"ready",row,[key]:value};`, false},
		{"last write", `const e:Event={kind:"ready",row,kind:"empty"};`, false},
		{"unknown", `const e:Event={kind:unknown(),row};`, false},
		{"branch agreement", init + `if(flag) e={kind:"ready",row};`, true},
		{"branch conflict", init + `if(flag) e={kind:"empty"};`, false},
		{"reassigned", init + `e=other;`, false},
		{"unrelated write", init + `e.note="changed";`, true},
		{"tag write", init + `e.kind=other.kind;`, false},
		{"aliased write", init + `const alias=e; alias.kind=other.kind;`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var want []string
			if tc.want {
				want = []string{"A.save"}
			}
			checkModelCalls(t, model, api, head+tc.body+" e.row.save() }", want)
		})
	}
}

// +case=An open index cannot change a declared tag during Extract.
// Check the field edge itself, since a later value join can discard never.
// +link=component://docs/compiler/analysis.md#索引签名
func TestTypeScriptNestedTagProjection(t *testing.T) {
	const model = `interface Meta { version:number }
export interface Payload { label:string }
type Packet<T> = Meta & (({state:"ready"} & T) | {state:"error"; reason:string} | {state:"idle"})
type Ready = Extract<Packet<Payload>, {state:"ready"}>
type Idle = Extract<Packet<Record<string, never>>, {state:"idle"}>
type Failed = Extract<Packet<Record<string, never>>, {state:"error"}> & {retry:boolean}
export interface Box { item: Ready | Idle | Failed }`
	const src = `import type {Box} from "./model"
export function run(input: Box) {
	let box: Readonly<Box> | undefined
	const read = () => {
		const selected = box?.item.state === "ready" ? box.item : undefined
		return selected?.label
	}
	const set = () => { box = input }
	box = input
	return read()
}`
	checkMemberReads(t, model, src, "label", map[string]string{"selected?.label": "Payload.label"}, cg.Constrained)
}
