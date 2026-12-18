package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=The same generic declaration serves distinct callers, including a callback
// whose contextual type depends on another argument at that very call.
// +link=component://docs/analysis.md#泛型实参推导
func TestTypeScriptInferredTypeArguments(t *testing.T) {
	const lib = `export interface Box<T> { current: T }
export function box<T>(value: T): Box<T> { return { current: value } }
export function unwrap<T>(value: Box<T>): T { return value.current }
export function identity<T>(value: T): T { return value }
export function visit<T>(items: readonly T[], fn: (value: T) => void): void {}
export function both<T>(one: T, two: T): T { return one }
export function lookup<A, B>(key: A, values: Promise<B[]>): Promise<B> { throw 0 }
export class Factory { make<T>(item: T): Box<T> { return box(item) } }
export type View<T> = Box<T>
export function viaAlias<T>(value: View<T>): T { return value.current }
export type Cycle = Box<Cycle>
export function recursive<T>(left: Cycle, right: T): T { return right }
export function fromBox<T>(box: Box<Box<T>>): T { return box.current.current }`
	const model = `export class A { save() {} }
export class B { save() {} }`
	const use = `import { A as Item, B } from "../model/items"
import { box, identity, visit, unwrap, both, lookup, Factory, Box, fromBox, viaAlias, recursive, Cycle } from "../lib/api"
class A { save() {} }
export async function run(
  a: Item, b: B, items: Item[], unknownValue: unknown, factory: Factory,
  pending: Promise<B[]>, nested: Box<Box<Item>>, cycle: Cycle
) {
  box(a).current.save()
  identity(b).save()
  visit(items, x => x.save())
  identity(new Item()).save()
  factory.make(b).current.save()
  unwrap(box(a)).save()
  both(a, a).save()
  both(a, b).save()
  both(a, unknownValue).save()
  both(a, ...items).save()
  identity<unknown>(a).save()
  identity(...items).save()
  const stored = box(b)
  stored.current.save()
  const result = await lookup(a, pending)
  result.save()
  fromBox(nested).save()
  identity(box(a)).current.save()
  viaAlias(box(b)).save()
  recursive(cycle, a).save()
  identity<Item>(b).save()
}`
	lines := strings.Split(use, "\n")
	const callback = "visit(items, x => x.save())"
	for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
		docs := []cg.Document{
			{Path: "app/use.ts", Content: []byte(use)},
			{Path: "lib/api.ts", Content: []byte(lib)},
			{Path: "model/items.ts", Content: []byte(model)},
		}
		g, _, err := cg.Build(t.Context(), "type-arguments", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{
			"box(a).current.save()":           "A.save",
			"identity(b).save()":              "B.save",
			callback:                          "A.save",
			"identity(new Item()).save()":     "A.save",
			"factory.make(b).current.save()":  "B.save",
			"unwrap(box(a)).save()":           "A.save",
			"both(a, a).save()":               "A.save",
			"stored.current.save()":           "B.save",
			"result.save()":                   "B.save",
			"fromBox(nested).save()":          "A.save",
			"identity(box(a)).current.save()": "A.save",
			"viaAlias(box(b)).save()":         "B.save",
			"recursive(cycle, a).save()":      "A.save",
			"identity<Item>(b).save()":        "A.save",
		}
		var proof string
		for _, rel := range g.Relations() {
			if rel.Kind != cg.Calls || rel.Location.Path != "app/use.ts" {
				continue
			}
			target, _ := g.Node(rel.Target)
			if target.Name != "save" {
				continue
			}
			expr := strings.TrimSpace(lines[rel.Location.Line-1])
			if target.Location.Path != "model/items.ts" || target.QualifiedName != want[expr] || rel.Confidence != cg.Constrained {
				t.Errorf("%s %s unexpected %s %s %s", level, expr, target.Location.Path, target.QualifiedName, rel.Confidence)
			}
			if expr == callback {
				proof = rel.ID
			}
			delete(want, expr)
		}
		if len(want) != 0 {
			t.Errorf("%s missing calls %v", level, want)
		}
		for _, label := range []string{"Document", "Directory"} {
			rows := query(t, g, "MATCH (:"+label+")-[d:depends_on]->(:"+label+") RETURN d", nil)
			found := 0
			for _, row := range rows {
				if slices.Contains(row["d"].(cg.Relation).SourceRelationIDs, proof) {
					found++
				}
			}
			if found != 1 {
				t.Errorf("%s lost %s callback evidence", level, label)
			}
		}
	}
}
