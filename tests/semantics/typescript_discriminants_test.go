package semantics_test

import "testing"

// +case=Only a closed instantiated tag can eliminate a union branch.
// +link=component://docs/analysis.md#控制流与类型收窄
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
// +link=component://docs/analysis.md#泛型实例化
func TestTypeScriptInheritedSubstitution(t *testing.T) {
	checkModelCalls(t, `export class A { save() {} }
export class Box<T> { row: T; get(): T { return this.row } }`, `import { Box, A } from "../model/items"
class Pair<T,U> extends Box<U> {}
export class Rows extends Pair<number,A> {}`, `import type { Rows } from "../api/list"
export function run(r: Rows) { r.row.save(); r.get().save() }`, []string{"A.save", "A.save"})
}

// +case=The same member name on two instances must resolve independently
// on the positive and negative branches, including a union-valued tag.
// +link=component://docs/analysis.md#控制流与类型收窄
func TestTypeScriptDiscriminantInstances(t *testing.T) {
	const model = `export class A { onlyA() {} }
export class B { save() {} }
export type Keys = "one" | "two"
export interface Entry<K, V> { kind: K; row: V }`
	const api = `import type { A, B, Keys, Entry } from "../model/items"
interface Item<V, K> extends Entry<K, V> {}
export type Items = Item<A, Keys> | Item<B, "three">
export type Flags = Entry<true, A> | Entry<false, B>
export type Codes = Entry<1, A> | Entry<2, B>`
	const use = `import type { Items, Flags, Codes } from "../api/list"
export function run(x: Items, y: Flags, z: Codes) {
    if (x.kind === "one" || x.kind === "two") x.row.onlyA()
    else x.row.save()
    if (y.kind) y.row.onlyA()
    else y.row.save()
    if (z.kind === 1) z.row.onlyA()
    else z.row.save()
}`
	checkModelCalls(t, model, api, use, []string{"A.onlyA", "A.onlyA", "A.onlyA", "B.save", "B.save", "B.save"})
}

// +case=The switch selector is tested before specializing the receiver.
// Fallthrough and return summaries both contribute cross-document evidence.
// +link=component://docs/analysis.md#结构化控制流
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
