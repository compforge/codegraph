package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
)

// +case=An alias call and its result selector use the same cross-file function.
func TestCallableBinding(t *testing.T) {
	for _, tc := range []struct{ path, source, model, defs, function, method string }{
		{"app.ts", `import {fetch} from './barrel'
export function run() { const first = fetch; const load = (first); load().save() }`,
			"model.ts", `export class Item { save() {} }
export function fetchItem(): Item { return new Item() }`, "fetchItem", "Item.save"},
		{"app.tsx", `import {load} from './model'
export function run() { load().save() }`, "model.ts", `export class Item { save() {} }
function fetchItem(): Item { return new Item() }
export const load = fetchItem`, "fetchItem", "Item.save"},
		{"client.go", `package app
import lib "example.org/model"
func run() { load := lib.Make; _, item := load(); item.Save() }`, "model/model.go", `package model
type Item struct{}
func Make() (int, Item) { return 0, Item{} }
func (Item) Save() {}`, "Make", "Item.Save"},
		{"app.go", `package app
func run() { load := Make; load().Save() }`, "model.go", `package app
type Item struct{}
func Make() Item { return Item{} }
func (Item) Save() {}`, "Make", "Item.Save"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			docs := []cg.Document{{Path: tc.path, Content: []byte(tc.source)}, {Path: tc.model, Content: []byte(tc.defs)}}
			if tc.path == "app.ts" {
				docs = append(docs, cg.Document{Path: "barrel.ts", Content: []byte(`export {fetchItem as fetch} from './model'`)})
			}
			g, report, err := cg.Build(t.Context(), "aliases", docs, cg.Options{ModulePath: "example.org"})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{tc.function: true, tc.method: true}
			aliasRead := false
			for _, r := range g.Relations() {
				if r.Location.Path != tc.path {
					continue
				}
				if r.Kind == cg.Reads && r.Location.StartByte == strings.LastIndex(tc.source, "load") {
					n, _ := g.Node(r.Target)
					aliasRead = n.Name == "load" && n.Location.Path == tc.path
				}
				if r.Kind != cg.Calls {
					continue
				}
				target, _ := g.Node(r.Target)
				if target.QualifiedName == tc.function && (r.Confidence != cg.Constrained || len(r.Evidence) == 0 || r.Evidence[0].Basis != "callable_binding") {
					t.Errorf("alias lost evidence: %+v", r)
				}
				if target.Location.Path != tc.model || !want[target.QualifiedName] {
					t.Errorf("unexpected call %s %v", target.QualifiedName, r.Evidence)
				}
				delete(want, target.QualifiedName)
			}
			if tc.path == "app.ts" && !aliasRead {
				t.Error("missing lexical read of load")
			}
			if len(want) > 0 {
				t.Errorf("missing %v, diagnostics %+v", want, report.Diagnostics)
			}
		})
	}
}

// +case=Unknown writes, shadowed names, cycles and type-only imports do not prove a function target.
func TestUnknownCallable(t *testing.T) {
	src := `import type { fetchItem, Box } from './model'
function fetch() {}
function run(fetch: () => void) { const local = fetch; local() }
let mutable = fetch; mutable = unknown; mutable()
const first = second, second = first; second()
const missing = fetchItem; missing()
fetchItem(); new Box()`
	g, _, err := cg.Build(t.Context(), "unknown", []cg.Document{
		{Path: "app.tsx", Content: []byte(src)},
		{Path: "model.ts", Content: []byte("export function fetchItem() {} export class Box {}")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Kind == cg.Calls && r.Location.Path == "app.tsx" {
			t.Errorf("unexpected call %s", src[r.Location.StartByte:r.Location.EndByte])
		}
	}
}

// +case=A returned function owns its calls and reads of typed results.
func TestClosureResultBinding(t *testing.T) {
	const src = "import { load } from './model'; export function run() { return () => load().title }"
	const model = "export interface Item {title: string} export function load(): Item { throw 0 }"
	g, _, err := cg.Build(t.Context(), "closure", []cg.Document{
		{Path: "app.ts", Content: []byte(src)}, {Path: "model.ts", Content: []byte(model)},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var call, read bool
	for _, r := range g.Relations() {
		if r.Location.Path != "app.ts" {
			continue
		}
		target, _ := g.Node(r.Target)
		if r.Kind == cg.Calls && target.Name == "load" {
			call = true
		} else if r.Kind == cg.Reads && target.QualifiedName == "Item.title" {
			read = true
		} else {
			continue
		}
		if owner, _ := g.Node(r.Source); owner.QualifiedName != "run.=>" {
			t.Errorf("unexpected closure owner %s", owner.QualifiedName)
		}
	}
	if !call || !read {
		t.Fatalf("closure dependencies: call=%t read=%t", call, read)
	}
}
