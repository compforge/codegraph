package tsgo_test

import (
	"context"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
)

// +case=Changing only the virtual project rechecks the same source spans.
// A shadowed alias and opaque or invalid receivers keep their original gaps.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestProjectReceiverEvidence(t *testing.T) {
	const source = `import {output as value} from "@model"
import {make} from "./lib/model"
// α🙂
export function run() {
  value.label.trim()
  value.rows.push(make())
  return value.rows.length
}
export function shadow(value: any) { value.label.trim() }
export function opaque(input: unknown) { input.trim() }
export function invalid() { value.label.noSuchMethod() }
`
	b, err := cg.NewBuilder("project", cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []cg.Document{
		{Path: "app.tsx", Content: []byte(source)},
		{Path: "lib/model.ts", Content: []byte("export function make() { return 1 }")},
	} {
		f, err := b.Extract(t.Context(), d)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	for _, typ := range []string{"", "string", "any"} {
		if typ != "" {
			p := tsgo.Project{
				Files: map[string]string{"model/index.d.ts": "export declare const output: {label:" + typ + ", rows:" + typ + "[]}"},
				Paths: map[string][]string{"@model": {"../node_modules/model/index.d.ts"}},
			}
			provider := tsgo.New(p)
			p.Files["model/index.d.ts"] = ""
			p.Paths["@model"][0] = "missing"
			if err := b.SetInputs([]cg.Component{{Root: ".", TypeScriptProvider: provider}}, nil); err != nil {
				t.Fatal(err)
			}
		}
		g, report, err := b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}

		gaps := map[string]int{}
		shadow := false
		for _, d := range report.Diagnostics {
			if d.Location.Path == "app.tsx" {
				gaps[source[d.Location.StartByte:d.Location.EndByte]]++
				if d.Location.StartByte == strings.LastIndex(source, "value.label.trim()") && d.Code == "dynamic_call" {
					shadow = true
				}
			}
		}
		wantTrim := 2
		if typ == "string" {
			wantTrim = 1
		}
		if !shadow || gaps["value.label.trim()"] != wantTrim || gaps["input.trim()"] != 1 || gaps["value.label.noSuchMethod()"] != 1 {
			t.Errorf("%q gaps %+v", typ, gaps)
		}
		if (gaps["value.rows.push(make())"] == 0) != (typ != "") || (gaps["length"] == 0) != (typ != "") {
			t.Errorf("%q array gaps %+v", typ, gaps)
		}
		calls := 0
		for _, edge := range g.Relations() {
			if edge.Kind == cg.Calls {
				n, _ := g.Node(edge.Target)
				if n.Name != "make" || edge.Location.Path != "app.tsx" || edge.Location.StartByte != strings.Index(source, "make())") {
					t.Fatalf("unexpected call %+v to %+v", edge, n)
				}
				calls++
			}
		}
		if calls != 1 {
			t.Fatalf("calls %d", calls)
		}
	}
}

// +case=The checker sees newly admitted files on the next build. A failing
// project cannot displace that build's published graph.
func TestProjectInputsAndFailure(t *testing.T) {
	provider := tsgo.New(tsgo.Project{})
	b, err := cg.NewBuilder("inputs", cg.Options{Components: []cg.Component{{Root: ".", TypeScriptProvider: provider}}})
	if err != nil {
		t.Fatal(err)
	}
	var last *cg.Graph
	for _, doc := range []cg.Document{
		{Path: "use.ts", Content: []byte("import { read } from './source'; export function price() { return read().toFixed() }")},
		{Path: "source.ts", Content: []byte("type Result<T> = T extends { amount: infer R } ? R : never; export declare function read(): Result<{ amount: number }>")},
	} {
		f, err := b.Extract(t.Context(), doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Add(f); err != nil {
			t.Fatal(err)
		}
		g, report, err := b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		gap := false
		for _, d := range report.Diagnostics {
			if d.Message == "toFixed" {
				gap = true
			}
		}
		if gap != (doc.Path == "use.ts") {
			t.Fatalf("after %s: %v", doc.Path, report.Diagnostics)
		}
		last = g
	}
	for _, project := range []tsgo.Project{
		{Files: map[string]string{"../src/use.ts": "shadow"}},
		{Files: map[string]string{"a": "", "a/x.d.ts": ""}},
		{Roots: []string{"missing.d.ts"}},
	} {
		if err := b.SetInputs([]cg.Component{{Root: ".", TypeScriptProvider: tsgo.New(project)}}, nil); err != nil {
			t.Fatal(err)
		}
		if _, _, err := b.Build(t.Context()); err == nil || b.Result() != last {
			t.Fatalf("invalid project %+v: %v", project, err)
		}
	}
}

// +case=Declaration order cannot turn a conflicting receiver into a builtin.
// Unrelated properties in the same declaration file still contribute.
func TestConflictingReceiver(t *testing.T) {
	const source = `import { output, valid } from "model";
export function use() { output.label.trim(); valid.trim() }`
	for _, declarations := range []string{
		"export interface Output {label:string} export interface Output {label:number} export declare const output: Output",
		"export interface Output {label:number} export interface Output {label:string} export declare const output: Output",
		"export declare const output: {label:string}; export declare const output: {label:number}",
	} {
		p := tsgo.Project{Files: map[string]string{"model/index.d.ts": declarations + "; export declare const valid: string"}}
		_, report, err := cg.Build(t.Context(), "declarations", []cg.Document{{Path: "app.ts", Content: []byte(source)}},
			cg.Options{Components: []cg.Component{{Root: ".", TypeScriptProvider: tsgo.New(p)}}})
		if err != nil {
			t.Fatal(err)
		}
		var gaps []string
		for _, d := range report.Diagnostics {
			if d.Code == "dynamic_call" {
				gaps = append(gaps, source[d.Location.StartByte:d.Location.EndByte])
			}
		}
		if len(gaps) != 1 || gaps[0] != "output.label.trim()" {
			t.Errorf("%s: %v", declarations, gaps)
		}
	}
}

// +case=An unresolved initializer preserves an ordinary annotation. An
// erased runtime alias or an unproven mixed declaration cannot supply it.
// +link=component://docs/frontend/typescript.md#可见性与类型关系
func TestPartialAnnotatedReceiver(t *testing.T) {
	const source = `import type {erased} from './model'
interface Handler { run():void }
const partial:Handler = missing; const copy = partial
const invalid:Handler = erased
interface mixed {} const mixed:Handler = missing
partial.run(); copy.run(); invalid.run(); mixed.run()`
	project := pkg.ReceiverProject{Sources: map[string]string{
		"app.ts": source, "model.ts": `export const erased={ run(){} }`,
	}}
	var sites []pkg.MemberSite
	for _, name := range []string{"partial", "copy", "invalid", "mixed"} {
		start := strings.Index(source, name+".run()")
		end := start + len(name)
		sites = append(sites, pkg.MemberSite{Path: "app.ts", Name: "run", ReceiverStartByte: start, ReceiverEndByte: end, StartByte: end + 1, EndByte: end + 4})
	}
	proofs, err := tsgo.New(tsgo.Project{})(t.Context(), project, sites)
	if err != nil {
		t.Fatal(err)
	}
	member := strings.Index(source, "run():void")
	for i, site := range sites {
		proof, ok := proofs[site]
		if ok != (i < 2) || ok && (proof.Member.Path != "app.ts" || proof.Member.StartByte != member) {
			t.Errorf("%s: proof %+v present %t", source[site.ReceiverStartByte:site.EndByte], proof, ok)
		}
	}
}

// +case=Caller-supplied import targets take priority even through a re-export.
// A separate module still benefits from the same checker program.
func TestExplicitImportTargets(t *testing.T) {
	docs := []cg.Document{
		{Path: "source.ts", Content: []byte("type Result<T> = T extends { amount: infer R } ? R : never; export declare function read(): Result<{ amount: number }>")},
		{Path: "other.ts", Content: []byte("export declare function read(): unknown")},
		{Path: "bridge.ts", Content: []byte("export {read} from './source'")},
		{Path: "use.ts", Content: []byte("import {read} from './bridge'; export const price=read().toFixed()")},
		{Path: "independent.ts", Content: []byte("import {read} from './source'; export const other=read().toFixed()")},
	}
	b, err := cg.NewBuilder("targets", cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := b.Extract(t.Context(), docs[2])
	if err != nil {
		t.Fatal(err)
	}
	for _, targets := range [][]string{nil, {"other.ts"}, {"source.ts", "other.ts"}, {"source.ts"}} {
		rc := cg.Options{Components: []cg.Component{{Root: ".", TypeScriptProvider: tsgo.New(tsgo.Project{})}}, Imports: []cg.ImportResolution{{
			Document: "bridge.ts", Import: f.Imports[0], Targets: targets, Confidence: cg.Exact, Basis: "fixture",
		}}}
		_, report, err := cg.Build(t.Context(), "targets", docs, rc)
		if err != nil {
			t.Fatal(err)
		}
		var gaps []string
		for _, d := range report.Diagnostics {
			if d.Message == "toFixed" {
				gaps = append(gaps, d.Location.Path)
			}
		}
		matches := len(targets) == 1 && targets[0] == "source.ts"
		if matches && len(gaps) != 0 || !matches && (len(gaps) != 1 || gaps[0] != "use.ts") {
			t.Errorf("targets %v gaps %v", targets, gaps)
		}
	}
}

// +case=The default checker recovers an instance returned by a conditional
// type only after its declaration has been admitted. A local namesake cannot
// receive the call, and an explicit unresolved import invalidates the proof.
// +link=component://docs/compiler/README.md#局部编译
func TestPartialCompilationClass(t *testing.T) {
	const use = "import { load } from './model'; class Item { save(){} } export function run(){ load().save() }"
	const model = "// 名称\nexport class Item { save(){} } type Value<T> = T extends { item: infer R } ? R : never; export declare function load(): Value<{item: Item}>"
	b, err := cg.NewBuilder("partial", cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var imp cg.FactImport
	for i, doc := range []cg.Document{
		{Path: "app.tsx", Content: []byte(use)},
		{Path: "model.ts", Content: []byte(model)},
		{},
	} {
		if i < 2 {
			f, err := b.Extract(t.Context(), doc)
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				imp = f.Imports[0]
			}
			if err = b.Add(f); err != nil {
				t.Fatal(err)
			}
		} else if err = b.SetInputs(nil, []cg.ImportResolution{{Document: "app.tsx", Import: imp, Confidence: cg.Exact, Basis: "fixture"}}); err != nil {
			t.Fatal(err)
		}
		g, report, err := b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		save := 0
		for _, e := range g.Relations() {
			if e.Kind != cg.Calls {
				continue
			}
			target, _ := g.Node(e.Target)
			if target.Name != "save" {
				continue
			}
			if target.Location.Path != "model.ts" {
				t.Fatalf("wrong target %+v", target)
			}
			save++
		}
		if (i == 1 && save != 1) || (i != 1 && save != 0) {
			t.Fatalf("build %d calls=%d diagnostics=%+v", i, save, report.Diagnostics)
		}
	}
}

// +case=An erased import cannot prove a runtime call through a recovered type.
func TestTypeOnlyFactory(t *testing.T) {
	g, _, err := cg.Build(t.Context(), "erased", []cg.Document{
		{Path: "app.ts", Content: []byte("import type {load} from './model'; export function run(){load().save()}")},
		{Path: "model.ts", Content: []byte("export class Item { save(){} } type Unbox<T> = T extends {x:infer X} ? X : never; export declare function load(): Unbox<{x:Item}>")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range g.Relations() {
		if e.Kind == cg.Calls {
			if target, _ := g.Node(e.Target); target.Name == "save" {
				t.Fatalf("erased import produced %+v", e)
			}
		}
	}
}

// +case=Reordering ambiguous imports or re-exports never selects a method.
func TestAmbiguousFactory(t *testing.T) {
	const run = "export function run(){ load().save() }"
	const fromBridge = "import {load} from './bridge'; "
	for _, tc := range []struct {
		imports, bridge string
		want            int
	}{
		{fromBridge, "export * from './model';", 1},
		{"import {load} from './model'; import {load} from './other';", "", 0},
		{"import {load} from './other'; import {load} from './model';", "", 0},
		{fromBridge, "export * from './model'; export * from './other';", 0},
		{fromBridge, "export * from './other'; export * from './model';", 0},
		{fromBridge, "export {load} from './model'; export {load} from './other';", 0},
		{fromBridge, "export {load} from './other'; export {load} from './model';", 0},
	} {
		g, _, err := cg.Build(t.Context(), "imports", []cg.Document{
			{Path: "app.ts", Content: []byte(tc.imports + run)},
			{Path: "model.ts", Content: []byte("export class Item { save(){} } type Value<T> = T extends { item: infer R } ? R : never; export declare function load(): Value<{item: Item}>")},
			{Path: "other.ts", Content: []byte("export declare function load():number")},
			{Path: "bridge.ts", Content: []byte(tc.bridge + "\n")},
		}, cg.Options{})
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for _, e := range g.Relations() {
			if e.Kind == cg.Calls {
				if target, _ := g.Node(e.Target); target.Name == "save" {
					got++
				}
			}
		}
		if got != tc.want {
			t.Errorf("%+v save calls=%d", tc, got)
		}
	}
}

// +case=The same checker learns a workspace subpath only from the admitted
// manifest. Replacing the project or adding a duplicate removes the proof.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestWorkspaceReceiver(t *testing.T) {
	const manifest = `{"name":"@demo/core","exports":{"./api":"./api.ts"}}`
	const source = "import {read} from '@demo/core/api'; export function run(){ return read().toFixed() }"
	const api = "type Amount<T> = T extends {amount: infer R} ? R : never; export declare function read(): Amount<{amount:number}>"
	b, err := cg.NewBuilder("workspace", cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := b.Extract(t.Context(), cg.Document{Path: "app.tsx", Content: []byte(source)})
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Add(f); err != nil {
		t.Fatal(err)
	}
	add := func(path, content string) {
		t.Helper()
		doc, err := b.Extract(t.Context(), cg.Document{Path: path, Content: []byte(content)})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Add(doc); err != nil {
			t.Fatal(err)
		}
	}
	provider := tsgo.New(tsgo.Project{})
	check := func(name string, rc cg.Options, want bool) {
		t.Helper()
		if err := b.SetInputs(rc.Components, rc.Imports); err != nil {
			t.Fatal(err)
		}
		_, report, err := b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		known := true
		for _, d := range report.Diagnostics {
			if d.Location.Path == "app.tsx" && d.Message == "toFixed" {
				known = false
			}
		}
		if known != want {
			t.Errorf("%s known=%v diagnostics=%+v", name, known, report.Diagnostics)
		}
	}
	rc := cg.Options{Components: []cg.Component{{Root: ".", TypeScriptProvider: provider}}}
	add("lib/api.ts", api)
	check("no manifest", rc, false)
	add("lib/package.json", manifest)
	check("inferred", rc, true)
	check("default checker", cg.Options{}, true)
	for _, key := range []string{"@demo/core/api", "@demo/*"} {
		check("conflicting path "+key, cg.Options{Components: []cg.Component{{Root: ".", TypeScriptProvider: tsgo.New(tsgo.Project{
			Paths: map[string][]string{key: {"../node_modules/shadow.d.ts"}},
			Files: map[string]string{"shadow.d.ts": "export declare function read():number"},
		})}}}, false)
	}
	for _, tc := range []struct {
		name       string
		targets    []string
		confidence cg.Confidence
		want       bool
	}{
		{"agrees", []string{"lib/api.ts"}, cg.Exact, true},
		{"missing", nil, cg.Exact, false},
		{"ambiguous", []string{"lib/api.ts", "alt.ts"}, cg.Exact, false},
		{"unconfirmed", []string{"lib/api.ts"}, cg.Constrained, false},
	} {
		check(tc.name, cg.Options{Imports: []cg.ImportResolution{{
			Document: "app.tsx", Import: f.Imports[0], Targets: tc.targets, Confidence: tc.confidence, Basis: "package_entry",
		}}}, tc.want)
	}
	add("other/package.json", manifest)
	check("duplicate workspace", rc, false)
}

// +case=Origin belongs to the exact member. A callback property is a read,
// and a local union arm or merged declaration prevents an external proof.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestMemberOrigins(t *testing.T) {
	const source = `import type {Client} from "sdk"
declare const remote: Client, cache: WeakMap<object, string>
declare const mixed: Client | {size:number}
declare const maybe: Client | undefined
declare const local: {open():void}, erased:any
remote.open(); remote.size; remote.callback(); remote.optional; remote.bad
declare const view: DataView, bytes: Uint8Array, failure: TypeError
view.buffer; bytes.subarray(0); bytes.reduce((a,b)=>a+b); failure.message
cache.get({}); mixed.size; maybe.size; maybe?.size; local.open(); erased.open()`
	check := tsgo.New(tsgo.Project{Files: map[string]string{"sdk/index.d.ts": `
 export interface Client { open():void; size:number; callback:()=>void; optional?:string; bad:string }
 export interface Client { bad:number }`}})
	open := strings.Index(source, "open():void")
	local := pkg.ReceiverType{Member: pkg.Location{Path: "app.ts", StartByte: open, EndByte: open + len("open")}}
	external := pkg.ReceiverType{MemberOrigin: pkg.OriginExternal}
	externalMethod := pkg.ReceiverType{MemberOrigin: pkg.OriginExternal, Method: true}
	builtin := pkg.ReceiverType{MemberOrigin: pkg.OriginBuiltin}
	builtinMethod := pkg.ReceiverType{MemberOrigin: pkg.OriginBuiltin, Method: true}
	unknown := pkg.ReceiverType{}
	checks := []struct {
		expr string
		want pkg.ReceiverType
	}{
		{"remote.open", externalMethod}, {"remote.size", external},
		{"remote.callback", external}, {"remote.optional", unknown}, {"remote.bad", unknown},
		{"view.buffer", builtin}, {"bytes.subarray", builtinMethod},
		{"bytes.reduce", builtinMethod}, {"failure.message", builtin},
		{"cache.get", builtinMethod}, {"mixed.size", unknown}, {"maybe.size", unknown},
		{"maybe?.size", external}, {"local.open", local}, {"erased.open", unknown},
	}
	var sites []pkg.MemberSite
	for _, tc := range checks {
		start := strings.Index(source, tc.expr)
		recv, name, _ := strings.Cut(tc.expr, ".")
		end := start + len(tc.expr)
		sites = append(sites, pkg.MemberSite{Path: "app.ts", Name: name, StartByte: end - len(name), EndByte: end, ReceiverStartByte: start, ReceiverEndByte: start + len(strings.TrimSuffix(recv, "?"))})
	}
	got, err := check(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": source}}, sites)
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range checks {
		proof, ok := got[sites[i]]
		if ok != (tc.want != unknown) || proof != tc.want {
			t.Errorf("%s: got %+v (present=%t), want %+v", tc.expr, proof, ok, tc.want)
		}
	}
}

// +case=Knowing a callback property's declaration does not identify the
// function stored there. The argument still binds to its source declaration.
func TestExternalMemberDispatch(t *testing.T) {
	const source = `import {client} from "sdk"
 import {arg} from "./lib"
 export function run() { client.send(arg()); client.callback(arg()) }`
	provider := tsgo.New(tsgo.Project{Files: map[string]string{"sdk/index.d.ts": "export declare const client: {send(n:number):void; callback:(n:number)=>void}"}})
	g, report, err := cg.Build(t.Context(), "members", []cg.Document{
		{Path: "main.ts", Content: []byte(source)},
		{Path: "lib.ts", Content: []byte("export function arg(){return 1}")},
	}, cg.Options{Components: []cg.Component{{Root: ".", TypeScriptProvider: provider}}})
	if err != nil {
		t.Fatal(err)
	}
	var gaps []string
	for _, d := range report.Diagnostics {
		if d.Code == "dynamic_call" || d.Code == "unresolved_call" {
			gaps = append(gaps, d.Message)
		}
	}
	if len(gaps) != 1 || gaps[0] != "callback" {
		t.Fatalf("dispatch gaps: %+v", report.Diagnostics)
	}
	calls := 0
	for _, edge := range g.Relations() {
		if edge.Kind == cg.Calls {
			target, _ := g.Node(edge.Target)
			if target.Location.Path != "lib.ts" || target.Name != "arg" {
				t.Fatalf("unexpected call %+v", edge)
			}
			calls++
		}
	}
	if calls != 2 {
		t.Fatalf("argument calls %d", calls)
	}
}

// +case=Extending an instance interface preserves the library constructor.
// A second value declaration cannot justify the same narrowing.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestAugmentedInstanceGuard(t *testing.T) {
	const source = `function describe(value: unknown) {
  if (value instanceof Error) return value.message
}`
	start := strings.Index(source, "value.message")
	site := pkg.MemberSite{Path: "app.ts", Name: "message", ReceiverStartByte: start, ReceiverEndByte: start + 5, StartByte: start + 6, EndByte: start + 13}
	input := pkg.ReceiverProject{Sources: map[string]string{"app.ts": source}}
	for _, tc := range []struct {
		ambient string
		want    pkg.TargetOrigin
	}{
		{"interface Error { context?: string }", pkg.OriginBuiltin},
		{"declare var Error: ErrorConstructor", ""},
	} {
		project := tsgo.Project{Files: map[string]string{"ambient.d.ts": tc.ambient}, Roots: []string{"ambient.d.ts"}}
		got, err := tsgo.New(project)(t.Context(), input, []pkg.MemberSite{site})
		if err != nil {
			t.Fatal(err)
		}
		if got[site].MemberOrigin != tc.want {
			t.Errorf("%s: got %+v, want origin %q", tc.ambient, got[site], tc.want)
		}
	}
}

// +case=An ambient extension of a standard interface belongs only to its project.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestStandardLibraryIsolation(t *testing.T) {
	const source = "declare const text: string; text.extra()"
	start := strings.Index(source, "text.extra")
	site := pkg.MemberSite{Path: "app.ts", Name: "extra", ReceiverStartByte: start, ReceiverEndByte: start + 4, StartByte: start + 5, EndByte: start + 10}
	input := pkg.ReceiverProject{Sources: map[string]string{"app.ts": source}}
	augmented := tsgo.Project{Files: map[string]string{"ambient.d.ts": "interface String { extra(): void }"}, Roots: []string{"ambient.d.ts"}}
	for _, tc := range []struct {
		project tsgo.Project
		want    pkg.TargetOrigin
	}{{augmented, pkg.OriginExternal}, {tsgo.Project{}, ""}} {
		got, err := tsgo.New(tc.project)(t.Context(), input, []pkg.MemberSite{site})
		if err != nil {
			t.Fatal(err)
		}
		if got[site].MemberOrigin != tc.want {
			t.Errorf("roots %v: got %+v, want origin %q", tc.project.Roots, got[site], tc.want)
		}
	}
}

// +case=Only a matching declaration name span from an admitted file can
// produce a source read, even when a custom provider supplies the proof.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestSourceMemberLocation(t *testing.T) {
	const model = "export interface Record { left: number; right: number }"
	for _, tc := range []struct {
		path, name string
		want       int
	}{
		{"model.ts", "left", 1}, {"model.ts", "right", 0}, {"model.ts", "lef", 0}, {"absent.ts", "left", 0},
	} {
		provider := func(_ context.Context, _ pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
			start := strings.Index(model, tc.name)
			got := map[pkg.MemberSite]pkg.ReceiverType{}
			for _, s := range sites {
				got[s] = pkg.ReceiverType{Member: pkg.Location{Path: tc.path, StartByte: start, EndByte: start + len(tc.name)}}
			}
			return got, nil
		}
		g, _, err := cg.Build(t.Context(), "proof", []cg.Document{
			{Path: "model.ts", Content: []byte(model)}, {Path: "use.ts", Content: []byte("export function read(v:any){return v.left}")},
		}, cg.Options{Components: []cg.Component{{Root: ".", TypeScriptProvider: provider}}})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, rel := range g.Relations() {
			if rel.Kind == cg.Reads && rel.Location.Path == "use.ts" {
				if target, _ := g.Node(rel.Target); target.Location.Path == "model.ts" {
					count++
				}
			}
		}
		if count != tc.want {
			t.Fatalf("%s %q: got %d reads, want %d", tc.path, tc.name, count, tc.want)
		}
	}
}

// +case=An imported result keeps the callee range in the factory's file.
// Valid member coordinates cannot repair a mismatched function proof.
func TestCopiedFactoryProofLocation(t *testing.T) {
	const model = `export class Item { save(){} }
export function make(){ return new Item() } export function fake(){ return new Item() }
const alias=make; export const result=(alias)();`
	const use = `import {result} from './factory'; export function run(){ result.save() }`
	const path = "factory.ts"
	sdk := tsgo.New(tsgo.Project{})
	for _, corrupt := range []string{"", "function", "callee"} {
		provider := func(ctx context.Context, project pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
			out, err := sdk(ctx, project, sites)
			for site, proof := range out {
				if site.Path != "app.js" || site.Name != "save" {
					continue
				}
				start := strings.Index(model, "make()")
				if proof.Function.Path != path || proof.Function.StartByte != start || proof.Function.EndByte != start+4 ||
					proof.CalleeEndByte != strings.Index(model, "(alias)")+len("(alias)") {
					t.Fatalf("unexpected SDK proof %+v", proof)
				}
				switch corrupt {
				case "function":
					proof.Function.StartByte = strings.Index(model, "fake()")
					proof.Function.EndByte = proof.Function.StartByte + 4
				case "callee":
					proof.CalleeEndByte--
				}
				out[site] = proof
			}
			return out, err
		}
		g, _, err := cg.Build(t.Context(), "locations", []cg.Document{
			{Path: path, Content: []byte(model)}, {Path: "app.js", Content: []byte(use)},
		}, cg.Options{Components: []cg.Component{{Root: ".", TypeScriptProvider: provider}}})
		if err != nil {
			t.Fatal(err)
		}
		var calls int
		for _, edge := range g.Relations() {
			if edge.Kind == cg.Calls && edge.Location.Path == "app.js" {
				n, _ := g.Node(edge.Target)
				if n.QualifiedName != "Item.save" || n.Location.Path != path {
					t.Fatal(n, edge)
				}
				calls++
			}
		}
		if (calls == 1) != (corrupt == "") || calls > 1 {
			t.Errorf("corruption %q produced %d calls", corrupt, calls)
		}
	}
}

// +case=Overloads that differ only in result type agree on the callback
// receiver. A conflicting parameter in another overload blocks that proof.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestSourceMemberOverloads(t *testing.T) {
	const source = `interface Item { label: string }
declare function choose(f:(v: Item)=>number):number
declare function choose(f:(v: Item)=>string):string
declare function uncertain(f:(v: Item)=>string):string
declare function uncertain(f:(v: unknown)=>number):number
choose(v=>v.label)
uncertain(v=>v.label)`
	var sites []pkg.MemberSite
	for _, prefix := range []string{"choose(v=>", "uncertain(v=>"} {
		start := strings.Index(source, prefix) + len(prefix)
		sites = append(sites, pkg.MemberSite{Path: "app.ts", Name: "label", ReceiverStartByte: start, ReceiverEndByte: start + 1, StartByte: start + 2, EndByte: start + 7})
	}
	got, err := tsgo.New(tsgo.Project{})(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": source}}, sites)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[sites[0]].Member.Path != "app.ts" || got[sites[0]].Member.StartByte != strings.Index(source, "label") {
		t.Fatalf("proofs: %+v", got)
	}
}

// +case=The checker selects overloads and projects index values from supplied
// declarations. A missing or unknown result cannot supply a string method.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationSignatureOptions(t *testing.T) {
	check := tsgo.New(tsgo.Project{Files: map[string]string{"sdk/index.d.ts": `
export function pick():unknown
export function pick(options:{mode:"true"}):string
export function pick(options:{mode?:true}):number
export function pick(options:{mode:unknown}):unknown
export const table:{[key:number]:string}`}})
	const src = `import {pick,table} from "sdk"
declare const mode:unknown
const omitted=pick(), empty=pick({}), dynamic=pick({mode})
const text=pick({mode:"true"}), neither=pick({mode:false})
const indexed=table[0], missing=table["label"]
omitted.trim(); empty.toFixed(); dynamic.trim(); text.trim(); neither.trim()
indexed.trim(); missing.trim()`
	checks := []struct{ expr, want string }{
		{"omitted.trim", ""}, {"empty.toFixed", "number"}, {"dynamic.trim", ""},
		{"text.trim", "string"}, {"neither.trim", ""}, {"indexed.trim", "string"}, {"missing.trim", ""},
	}
	var sites []pkg.MemberSite
	for _, tc := range checks {
		start := strings.Index(src, tc.expr)
		recv, name, _ := strings.Cut(tc.expr, ".")
		sites = append(sites, pkg.MemberSite{Path: "app.ts", Name: name, ReceiverStartByte: start, ReceiverEndByte: start + len(recv), StartByte: start + len(recv) + 1, EndByte: start + len(tc.expr)})
	}
	got, err := check(t.Context(), pkg.ReceiverProject{Sources: map[string]string{"app.ts": src}}, sites)
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range checks {
		proof, ok := got[sites[i]]
		if ok != (tc.want != "") || proof.Builtin != tc.want {
			t.Errorf("%s: got %+v, want %q", tc.expr, proof, tc.want)
		}
	}
}
