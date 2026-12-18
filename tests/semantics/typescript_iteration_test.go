package semantics_test

import "testing"

// +case=Across a module boundary, the chosen slot alone determines the
// method target, even if the key and the value share the same method name.
// +link=component://docs/analysis.md#迭代与位置投影
func TestTypeScriptIteration(t *testing.T) {
	const model = `export class Key { save() {} }
export class Item { save() {} }`
	const api = `import { Key, Item } from "../model/items"
export type { Key, Item }
export type Pair<T> = readonly [Key, T]
export function rows(): readonly Item[] { throw 0 }
export function pairs(): Iterable<Pair<Item>> { throw 0 }
export function table(): ReadonlyMap<Key, Item> { throw 0 }
export function make() { return new Map<string, Item>() }
export function second<T>(pair: readonly [Key, T]): T { throw 0 }
export function entry<T>(p: [number, T]): T { return p[1] }
export function lookup<T>(items: ReadonlyMap<Key, T>): T { throw 0 }
export class Store { get(key: Key): Key { throw 0 } values(): Iterable<Key> { throw 0 } }`
	const head = `import { rows, pairs, table, make, second, entry, lookup, Store } from "../api/list"
import type { Key, Item, Pair } from "../api/list"
export function run(key: Key, i: number, pair: Pair<Item>, store: Store) {
  const xs = rows()
  const dict = table();
`
	item, key := []string{"Item.save"}, []string{"Key.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"tuple index", "pair[1].save()", item},
		{"tuple binding", "const [k] = pair; k.save()", key},
		{"skip slot", "const [/* key */, x] = pair; x.save()", item},
		{"nested", "const p: [Key, [Item, Key]] = missing; const [, [x]] = p; x.save()", item},
		{"labels", "const p: [key: Key, value: Item] = missing; p[1].save()", item},
		{"unknown sibling", "const p: [unknown, Item] = missing; p[1].save()", item},
		{"iteration of tuple", "for (const x of pair) x.save()", []string{"Item.save", "Key.save"}},
		{"iteration of iterable", "for (const [,x] of pairs()) x.save()", item},
		{"iterator spread", "[...pairs()].map(([,x]) => x.save())", item},
		{"generic tuple", "second(pair).save()", item},
		{"generic synthesized tuple", "for (const p of xs.entries()) entry(p).save()", item},
		{"bound iterable", "function each<T extends Iterable<Item>>(ys: T) {for(const x of ys) x.save()}", item},
		{"bound map", "function get<T extends Map<Key, Item>>(m: T) {m.get(key)?.save()}", item},
		{"array entries", "for (const [,x] of xs.entries()) x.save()", item},
		{"array keys", "for (const k of xs.keys()) xs[k].save()", item},
		{"filtered elements", "const ys: Pick<Item, 'save'>[] = missing; for(const y of ys.values()) y.save()", item},
		{"filtered method", "const m: Omit<Map<Key, Item>, 'get'> = missing; m.get(key).save()", nil},
		{"array values", "for (const x of xs.values()) x.save()", item},
		{"array index", "for (const [k,x] of xs.entries()) xs[k].save()", item},
		{"array spread", "[...xs.entries()].map(([,x]) => x.save())", item},
		{"map key", "for (const [k] of dict) k.save()", key},
		{"map value", "for (const [,x] of dict.entries()) x.save()", item},
		{"map spread", "[...dict][0][1].save()", item},
		{"map keys", "for (const k of dict.keys()) k.save()", key},
		{"map values", "[...dict.values()].map(x => x.save())", item},
		{"map lookup", "dict.get(key)?.save()", item},
		{"map constructor", "make().get('a')?.save()", item},
		{"generic map", "lookup(dict).save()", item},
		{"declared method", "store.get(key).save()", key},
		{"declared iterable", "for (const x of store.values()) x.save()", key},
		{"shadowed type", "interface Map<K,V> {get(k: K): Key}; const m: Map<Key,Item> = missing; m.get(key).save()", key},
		{"shadowed value", "class Map<K,V> {get(k: K): Key {throw 0}}; new Map<Key,Item>().get(key).save()", key},
		{"untyped map", "new Map().get(key).save()", nil},
		{"unknown slot", "const p: [Item, unknown] = missing; p[1].save()", nil},
		{"rest tuple", "const p: [...Key[], Item] = missing; p[0].save()", nil},
		{"out of range", "pair[2].save()", nil},
		{"dynamic index", "pair[i].save()", nil},
		{"iterator index", "xs.values()[0].save()", nil},
		{"iterator callback", "dict.values().map(x => x.save())", nil},
		{"map index", "dict[0].save()", nil},
		{"map is not tuple", "second(dict).save()", nil},
		{"tuple is not map", "lookup(pair).save()", nil},
		{"index is not item", "for (const [k] of xs.entries()) k.save()", nil},
		{"unknown iteration", "for (const x of missing.values()) x.save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkArrayCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}
