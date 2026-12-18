package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=Resolve each parameter at the declaration or type application that
// supplied it, even with a same-named local type or a method named map.
// +link=component://docs/analysis.md#上下文类型
func TestContextualSignatures(t *testing.T) {
	const model = `export class Item { save() {} }
export type Handler = (this: void, key: string, item: Item) => void`
	const api = `import { Item, Handler } from "./model"
export function visit(this: void, key: string, fn: Handler) {}
export class Store<T> {
  map(fn: (item: T) => void) {}
  handle(opts: { run: (item: Item) => void }) {}
  listen(fn: (item: Item) => void) {}
}
export function store(): Store<Item> { throw 0 }`
	const use = `import { store, visit as invoke } from "./api"
import type { Handler } from "./model"
import * as api from "./api"
class Item { save() {} }
const typed: Handler = (key, a) => a.save()
function build(): Handler { return (key, b) => b.save() }
export function run() {
  invoke("key", (key, c) => c.save())
  store().map(d => d.save())
  store().handle({ run: e => e.save() })
  store().listen(function(f) { f.save() })
  store().listen((g: Item) => g.save())
  api.visit("key", (key, i) => i.save())
  api.store().listen(j => j.save())
  const alias = invoke
  alias("key", function(this: void, key, h) { h.save() })
}`
	for _, path := range []string{"use.ts", "use.tsx"} {
		t.Run(path, func(t *testing.T) {
			g, report, err := cg.Build(t.Context(), "context", []cg.Document{
				{Path: "model.ts", Content: []byte(model)},
				{Path: "api.ts", Content: []byte(api)},
				{Path: path, Content: []byte(use)},
			}, cg.Options{Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]string{}
			for _, name := range []string{"a", "b", "c", "d", "e", "f", "h", "i", "j"} {
				want[strings.Index(use, name+".save()")] = "model.ts"
			}
			want[strings.Index(use, "g.save()")] = path
			for _, r := range g.Relations() {
				if r.Kind != cg.Calls || r.Location.Path != path {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.Name != "save" {
					continue
				}
				at := r.Location.StartByte
				if n.Location.Path != want[at] || n.QualifiedName != "Item.save" || r.Confidence != cg.Constrained {
					t.Errorf("unexpected call at %d to %s %s (%s)", at, n.Location.Path, n.QualifiedName, r.Confidence)
				}
				delete(want, at)
			}
			for at, target := range want {
				t.Errorf("missing %s -> %s, diagnostics: %d", use[at:at+8], target, len(report.Diagnostics))
			}
		})
	}
}

// +case=Unknown slots, ambiguous receivers and explicit types never fall
// back to a same-named declaration.
func TestContextualSignatureBoundaries(t *testing.T) {
	const src = `interface Item { label: string }
interface Left { visit(fn: (x: Item) => void): void }
interface Right { visit(fn: (x: unknown) => void): void }
function visit(fn: (x: Item) => void) {}
function overloaded(fn: (x: unknown) => void): void
function overloaded(fn: (x: Item) => void): void
function overloaded(fn: (x: Item) => void) {}
class Overloaded {
  visit(fn: (x: unknown) => void): void
  visit(fn: (x: Item) => void): void
  visit(fn: (x: Item) => void) {}
}
function second(key: string, fn: (x: Item) => void) {}
function many(...fns: ((x: Item) => void)[]) {}
function generic<T>(fn: (x: T) => void) {}
function run(side: Left | Right, args: any[]) {
  visit((a: unknown) => a.label)
  visit((...b) => b.label)
  visit((c, d) => d.label)
  visit(...args, e => e.label)
  many(f => f.label)
  generic(g => g.label)
  side.visit(h => h.label)
  unknown(i => i.label)
  second(...args, j => j.label)
  overloaded(k => k.label)
  new Overloaded().visit(l => l.label)
}`
	g, _, err := cg.Build(t.Context(), "boundaries", []cg.Document{{Path: "use.ts", Content: []byte(src)}}, cg.Options{Admission: cg.AnalysisAdmission()})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Kind == cg.Reads || r.Kind == cg.BindsTo {
			if n, _ := g.Node(r.Target); n.Name == "label" {
				t.Errorf("unexpected %s at line %d to %s", r.Kind, r.Location.Line, n.QualifiedName)
			}
		}
	}
}
