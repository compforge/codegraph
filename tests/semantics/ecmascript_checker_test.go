package semantics_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=A factory alias keeps its lexical read while the SDK's method and the
// callable value point through a re-export to the same implementation file.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestECMAScriptFactoryAliases(t *testing.T) {
	const model = `export class Item { save() {} } export function fetchItem() { return new Item() }`
	for _, tc := range []struct{ name, path, imports, local string }{
		{"renamed import", "app/use.ts", `import {fetchItem as load} from '../lib/model';`, ""},
		{"module constant", "app/use.ts", `import {fetchItem} from '../lib/model'; const load = fetchItem;`, ""},
		{"local constant", "app/use.tsx", `import {fetchItem} from '../lib/model';`, `const load = fetchItem;`},
		{"two copies of re-export", "app/use.tsx", `import {fetch} from '../bridge/index';`, `const first = (fetch); const load = ((first));`},
	} {
		src := tc.imports + ` export function run(){ ` + tc.local + ` load().save() }`
		docs := []cg.Document{
			{Path: tc.path, Content: []byte(src)}, {Path: "lib/model.ts", Content: []byte(model)},
			{Path: "bridge/index.ts", Content: []byte(`export {fetchItem as fetch} from '../lib/model'`)},
		}
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			t.Run(tc.name+"/"+string(level), func(t *testing.T) {
				g, _, err := cg.Analyze(t.Context(), "factory", docs, cg.Options{Level: level})
				if err != nil {
					t.Fatal(err)
				}
				calls, localRead := 0, false
				for _, edge := range g.Relations() {
					if edge.Location.Path != tc.path {
						continue
					}
					n, _ := g.Node(edge.Target)
					site := src[edge.Location.StartByte:edge.Location.EndByte]
					if edge.Kind == cg.Reads && edge.Location.StartByte == strings.LastIndex(src, "load") && n.Name == "load" && n.Location.Path == tc.path {
						localRead = true
					}
					if edge.Kind != cg.Calls {
						continue
					}
					want, basis, confidence := "Item.save", "receiver_binding", cg.Constrained
					switch site {
					case "load()":
						want, basis = "fetchItem", "callable_binding"
						if tc.name == "renamed import" {
							basis, confidence = "imported_binding", cg.Exact
						}
					case "load().save()":
					default:
						t.Fatalf("unexpected call %q", site)
					}
					if n.Location.Path != "lib/model.ts" || n.QualifiedName != want || edge.Confidence != confidence || len(edge.Evidence) != 1 || edge.Evidence[0].Basis != basis {
						t.Fatalf("%s -> %s: %+v", site, n.QualifiedName, edge)
					}
					calls++
					checkDependencyEvidence(t, g, edge.ID)
				}
				if calls != 2 || tc.name != "renamed import" && !localRead {
					t.Fatalf("calls=%d lexical read=%t", calls, localRead)
				}
			})
		}
	}
}

// +case=Copied results and parentheses retain the originating invocation.
// Same-body reads before initialization cannot borrow a later factory.
func TestECMAScriptFactoryOrigins(t *testing.T) {
	const defs = `export class A { save(){} }
export class B { save(){} }
export function first(){return new A()} export function second(){return new B()}
export const good=first; export const bad:typeof first=second;
export const goodValue=(good)(); export const badValue=(bad)();`
	const use = `import {first, good, bad, goodValue, badValue} from '../model/defs';
export function run(){
  (good)().save(); (bad)().save(); (good()).save(); (bad()).save();
  const copy=good(); copy.save(); const wrong=bad(); wrong.save();
  goodValue.save(); badValue.save();
  try { early().save() } catch(e) {} const early=first;
  function later(){ late().save() } const late=first; later();
}
export function exit(){ return unreachable().save(); const unreachable=first; }`
	want := map[string][]string{
		"(good)().save()": {"A.save"}, "(bad)().save()": nil,
		"(good()).save()": {"A.save"}, "(bad()).save()": nil,
		"copy.save()": {"A.save"}, "wrong.save()": nil,
		"goodValue.save()": {"A.save"}, "badValue.save()": nil,
		"early()": nil, "early().save()": nil,
		"unreachable()": nil, "unreachable().save()": nil,
		"late()": {"first"}, "late().save()": {"A.save"},
	}
	for _, path := range []string{"app/use.ts", "app/use.js"} {
		checkECMAScriptSites(t, path, use, []cg.Document{{Path: "model/defs.ts", Content: []byte(defs)}}, want)
	}
}

// +case=A class store affects direct and copied calls on its instances.
// An inherited method with the same declaration can remain valid on a sibling.
func TestECMAScriptClassStores(t *testing.T) {
	const model = `export function replacement(){}
export class Base { save(){} }
export class Changed extends Base {}
export class Sibling extends Base {}
export class Own extends Base { constructor(){super(); this.save=replacement} }
export class Other { save(){} }`
	const source = `import {Changed, Sibling, Own, Other, replacement} from '../api/model';
export function run(){
  Changed.prototype.save=replacement;
  const x=new Changed(); const copied=x.save; copied(); x.save();
  const y=new Own(); const installed=y.save; installed(); y.save();
  const sibling=new Sibling(); sibling.save(); const other=new Other(); other.save();
}`
	checkECMAScriptSites(t, "app/run.js", source, []cg.Document{{Path: "api/model.js", Content: []byte(model)}}, map[string][]string{
		"copied()": nil, "x.save()": nil, "installed()": nil, "y.save()": nil,
		"sibling.save()": {"Base.save"}, "other.save()": {"Other.save"},
	})
}

func TestECMAScriptConflictingConstructorImports(t *testing.T) {
	const source = `import {Client} from '../a/client'; import {Client} from '../b/client';
export function run(){ const client=new Client(); client.send() }`
	const model = `export class Client { send(){} }`
	checkECMAScriptSites(t, "app/run.js", source, []cg.Document{
		{Path: "a/client.js", Content: []byte(model)}, {Path: "b/client.js", Content: []byte(model)},
	}, map[string][]string{"client.send()": nil})
}

// +case=Named and namespace imports use the same export binding for an
// instance, including when a local constant copies it before the member read.
func TestECMAScriptImportedInstances(t *testing.T) {
	const model = `export class Client { save(){} }
export const stable=new Client(); export let changing=new Client(); export const clash=new Client();`
	const source = `import {stable as renamed, changing} from '../api/model';
import * as ns from '../api/barrel';
export function run(){
  renamed.save(); changing.save(); ns.stable.save(); ns.changing.save(); ns.clash.save();
  const good=ns.stable, bad=ns.changing; good.save(); bad.save();
}`
	docs := []cg.Document{
		{Path: "api/model.ts", Content: []byte(model)},
		{Path: "api/other.ts", Content: []byte(`import {Client} from './model'; export const clash=new Client();`)},
		{Path: "api/barrel.ts", Content: []byte(`export * from './model'; export * from './other';`)},
	}
	for _, path := range []string{"app/use.ts", "app/use.js"} {
		checkECMAScriptSites(t, path, source, docs, map[string][]string{
			"renamed.save()": {"Client.save"}, "changing.save()": nil,
			"ns.stable.save()": {"Client.save"}, "ns.changing.save()": nil, "ns.clash.save()": nil,
			"good.save()": {"Client.save"}, "bad.save()": nil,
		})
	}
}

func checkECMAScriptSites(t *testing.T, path, source string, deps []cg.Document, want map[string][]string) {
	t.Helper()
	docs := append(deps, cg.Document{Path: path, Content: []byte(source)})
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(path+"/"+string(level), func(t *testing.T) {
			g, _, err := cg.Analyze(t.Context(), "origins", docs, cg.Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			got := map[string][]string{}
			for _, e := range g.Relations() {
				if e.Kind == cg.Calls && e.Location.Path == path {
					n, _ := g.Node(e.Target)
					text := source[e.Location.StartByte:e.Location.EndByte]
					got[text] = append(got[text], n.QualifiedName)
				}
			}
			for site, targets := range want {
				if !slices.Equal(got[site], targets) {
					t.Errorf("%s calls %v, want %v", site, got[site], targets)
				}
			}
		})
	}
}

// +case=A recovered signature or compatible return type cannot substitute for
// a conflicting, erased, reassigned or cyclic factory binding.
func TestECMAScriptFactoryConflicts(t *testing.T) {
	const defs = `export class A { save(){} } export class B { save(){} } export function first(){return new A()} export function second(){return new B()}`
	const imports = `import {first, second} from '../api/defs'; `
	for _, tc := range []struct{ name, preamble string }{
		{"annotated alias", imports + `const load: typeof first = second;`},
		{"mutable", imports + `let load=first; load=second;`},
		{"reassigned const", imports + `const load=first; load=second;`},
		{"unknown", imports + `const load: typeof first = missing;`},
		{"cycle", imports + `const load: typeof first = later; const later=load;`},
		{"type only", `import type {first} from '../api/defs'; const load=first;`},
		{"duplicate import", `import {first as f} from '../api/defs'; import {second as f} from '../api/defs'; const load=f;`},
		{"ambiguous star", `import {first} from '../api/barrel'; const load=first;`},
		{"reassigned import", imports + `first=second; const load=first;`},
	} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			t.Run(tc.name+"/"+string(level), func(t *testing.T) {
				g, _, err := cg.Analyze(t.Context(), "conflict", []cg.Document{
					{Path: "app/use.ts", Content: []byte(tc.preamble + ` export function use(){ load().save() }`)},
					{Path: "api/defs.ts", Content: []byte(defs)},
					{Path: "api/other.ts", Content: []byte(`export {second as first} from './defs'`)},
					{Path: "api/barrel.ts", Content: []byte(`export * from './defs'; export * from './other'`)},
				}, cg.Options{Level: level})
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range g.Relations() {
					if e.Kind == cg.Calls && e.Location.Path == "app/use.ts" {
						if n, _ := g.Node(e.Target); n.Name == "save" {
							t.Fatalf("unproven call to %s", n.QualifiedName)
						}
					}
				}
			})
		}
	}
}

// +case=The admitted JS, TS and TSX files share a checker. Exact imports and
// source language survive projection. Writes invalidate a selected method.
func TestECMAScriptMixedMemberCalls(t *testing.T) {
	const model = `export class Client { send(){} } export function ping(){} export function make(){return new Client()}`
	const source = `import {Client,ping,make} from '../api/model';
class Other { send(){} }
export function run(unknown){
  ping(); const client = new Client(); client.send();
  const alias=make; alias().send(); unknown.send();
  const copy = client; copy.send=ping; client.send();
}`
	for _, pair := range []struct{ use, model string }{{"js", "js"}, {"js", "tsx"}, {"ts", "js"}, {"tsx", "js"}} {
		path, targetPath := "app/use."+pair.use, "api/model."+pair.model
		docs := []cg.Document{{Path: path, Content: []byte(source)}, {Path: targetPath, Content: []byte(model)}}
		for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
			t.Run(pair.use+"-"+pair.model+"/"+string(level), func(t *testing.T) {
				opts := cg.Options{Level: level}
				g, report, err := cg.Analyze(t.Context(), "mixed", docs, opts)
				if err != nil {
					t.Fatal(err)
				}
				want := map[int]string{}
				if level != analysis.O0 {
					for site, name := range map[string]string{"ping()": "ping", "new Client()": "Client", "client.send()": "Client.send", "alias()": "make", "alias().send()": "Client.send", "unknown.send()": "Other.send"} {
						want[strings.Index(source, site)+len(site)] = name
					}
					want[strings.LastIndex(source, "client.send()")+len("client.send()")] = "ping"
				}
				for _, e := range g.Relations() {
					if e.Kind != cg.Calls || e.Location.Path != path {
						continue
					}
					site := source[e.Location.StartByte:e.Location.EndByte]
					n, _ := g.Node(e.Target)
					if want[e.Location.EndByte] != n.QualifiedName {
						t.Fatalf("unexpected %s -> %s", site, n.QualifiedName)
					}
					delete(want, e.Location.EndByte)
					if site == "unknown.send()" {
						if n.Location.Path != path || e.Confidence != cg.Speculative || len(e.Evidence) != 1 || e.Evidence[0].Basis != "method_name" {
							t.Fatal(e, n)
						}
						continue
					}
					if n.Location.Path != targetPath || site == "ping()" && e.Confidence != cg.Exact {
						t.Fatal(n, e)
					}
					checkDependencyEvidence(t, g, e.ID)
				}
				if len(want) != 0 || (report.Analysis.TypeSteps > 0) != (level != analysis.O0) {
					t.Fatal(want, report.Analysis)
				}
				if level != analysis.O0 {
					opts.Resources.Analysis.TypeSteps = report.Analysis.TypeSteps - 1
					partial, _, err := cg.Analyze(t.Context(), "budget", docs, opts)
					var budget *cg.BuildBudgetError
					if partial != nil || !errors.As(err, &budget) || budget.Resource != "TypeSteps" {
						t.Fatal(partial, err)
					}
				}
			})
		}
	}
}
