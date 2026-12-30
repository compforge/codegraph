package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Export navigation and the imported call select the same declaration,
// even with unrelated function expressions at module scope.
// +link=component://docs/compiler/analysis.md#模块导出表
func TestLocalExportAliases(t *testing.T) {
	const lib = `let other
other = () => 0
other = function run() {}
export function run() {}
export default () => 1`
	for _, ext := range []string{".ts", ".tsx", ".js"} {
		g, _, err := cg.Analyze(t.Context(), "aliases", []cg.Document{
			{Path: "lib" + ext, Content: []byte(lib)},
			{Path: "app.ts", Content: []byte("import fn, {run} from './lib'; fn(); run()")},
		}, cg.Options{})
		if err != nil {
			t.Fatal(err)
		}
		expected := map[string]int{"default": strings.LastIndex(lib, "=>"), "run": strings.LastIndex(lib, "run")}
		for _, rel := range g.Relations() {
			if rel.Kind != cg.Aliases {
				continue
			}
			source, _ := g.Node(rel.Source)
			if source.Kind != cg.Export {
				continue
			}
			target, _ := g.Node(rel.Target)
			at, ok := expected[source.Name]
			if !ok || target.NameLocation == nil || target.NameLocation.StartByte != at || rel.Confidence != cg.Exact {
				t.Fatalf("%s export %q aliases %+v", ext, source.Name, target)
			}
			delete(expected, source.Name)
		}
		if len(expected) != 0 {
			t.Fatalf("%s missing aliases %v", ext, expected)
		}
	}
}

// +case=A type-only route can query a runtime declaration across a cycle.
// Distinct value declarations remain separate constrained candidates.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestTypeScriptCyclicValueQueries(t *testing.T) {
	const src = `import {type load} from '../bridge/a';
export type Signature = typeof load;
export function invalid(){ return load() }`
	for _, distinct := range []bool{false, true} {
		route := "../model/one"
		if distinct {
			route = "../model/two"
		}
		docs := []cg.Document{
			{Path: "bridge/a.ts", Content: []byte(`export * from './b'; export * from '../model/one'`)},
			{Path: "bridge/b.ts", Content: []byte(`export * from './a'; export * from '` + route + `'`)},
			{Path: "model/one.ts", Content: []byte(`export interface load {} export function load(){}`)},
			{Path: "model/two.ts", Content: []byte(`export function load(){}`)},
			{Path: "app/use.tsx", Content: []byte(src)},
		}
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			g, _, err := cg.Analyze(t.Context(), "cycle", docs, cg.Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			targets := map[string]cg.Confidence{"model/one.ts": cg.Exact}
			if distinct {
				targets["model/one.ts"], targets["model/two.ts"] = cg.Constrained, cg.Constrained
			}
			for _, e := range g.Relations() {
				if e.Location.Path != "app/use.tsx" {
					continue
				}
				if e.Kind == cg.Calls {
					t.Errorf("type-only import supplied call %+v", e)
				}
				if e.Location.StartByte != strings.Index(src, "load;") || e.Kind != cg.UsesType && e.Kind != cg.Reads && e.Kind != cg.Uses {
					continue
				}
				n, _ := g.Node(e.Target)
				if n.Location == nil || n.Kind != cg.Function || n.Name != "load" || e.Kind != cg.UsesType || targets[n.Location.Path] != e.Confidence {
					t.Fatalf("%s distinct=%t unexpected type query %+v → %+v", level, distinct, e, n)
				}
				delete(targets, n.Location.Path)
			}
			if len(targets) > 0 {
				t.Fatalf("%s distinct=%t missing query targets %v", level, distinct, targets)
			}
		}
	}
}

// +case=Shared type/value names authorize factory results only through a
// stable runtime origin, including returned copies and const arrow factories.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestTypeScriptMixedFactoryValues(t *testing.T) {
	const model = `export class A { save(){} } export class B { save(){} }
export const obj=new A(); export interface make{}; export const make=()=>new A()`
	const body = `function factory(){ const copy:typeof obj=obj; return copy }
interface get{} const get=factory;
const result=get(); interface copied{} const copied=result;
export function entry(){ get().save(); copied.save(); make().save() }`
	for _, tc := range []struct {
		name, imported, barrel string
		want                   []string
	}{
		{"value", `import {obj, make} from '../bridge'`, `export * from './model/api'`, []string{"A.save"}},
		{"import type", `import type {obj, make} from '../bridge'`, `export * from './model/api'`, nil},
		{"export type", `import {obj, make} from '../bridge'`, `export type {obj,make} from './model/api'`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkECMAScriptSites(t, "app/entry.ts", tc.imported+";\n"+body, []cg.Document{
				{Path: "model/api.ts", Content: []byte(model)}, {Path: "bridge.ts", Content: []byte(tc.barrel)},
			}, map[string][]string{"get().save()": tc.want, "copied.save()": tc.want, "make().save()": tc.want})
		})
	}
	checkECMAScriptSites(t, "app/entry.ts", `import {A,B} from '../model/api';
interface x{} let x=new A(); x=new B(); export function entry(){x.save()}`, []cg.Document{
		{Path: "model/api.ts", Content: []byte(model)},
	}, map[string][]string{"x.save()": nil})
}

// +case=A mixed factory binding uses the unique runtime declaration reached
// through a barrel, including when the constructor itself is imported.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestTypeScriptMixedFactoryExports(t *testing.T) {
	const src = `import {obj,C} from '../bridge';
function instance(){return obj} function construct(){return new C()}
interface first{} const first=instance; interface second{} const second=construct;
export function run(){first().save(); second().save()}`
	for _, tc := range []struct {
		name, barrel string
		want         []string
	}{
		{"conflict", `export * from './left'; export * from './right'`, nil},
		{"diamond", `export * from './left'; export * from './via'`, []string{"A.save"}},
		{"explicit", `export * from './left'; export * from './right'; export {obj,C} from './right'`, []string{"B.save"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkECMAScriptSites(t, "app/use.ts", src, []cg.Document{
				{Path: "left.ts", Content: []byte(`export class A {save(){}} export {A as C}; export const obj=new A()`)},
				{Path: "right.ts", Content: []byte(`export class B {save(){}} export {B as C}; export const obj=new B()`)},
				{Path: "via.ts", Content: []byte(`export * from './left'`)},
				{Path: "bridge.ts", Content: []byte(tc.barrel)},
			}, map[string][]string{"first().save()": tc.want, "second().save()": tc.want})
		})
	}
}

func TestTypeScriptNamespaceBindingConflicts(t *testing.T) {
	for name, src := range map[string]string{
		"root":   `namespace N {export function f(){}} const N={f(){}};`,
		"member": `namespace N {export function f(){} export const f=()=>1}`,
	} {
		t.Run(name, func(t *testing.T) {
			checkECMAScriptSites(t, "use.ts", src+` export function run(){N.f()}`, nil, map[string][]string{"N.f()": nil})
		})
	}
}
