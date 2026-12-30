package semantics_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

func declarationOptions() cg.Options {
	return cg.Options{Components: []cg.Component{{Root: "app", TypeScriptDeclarations: &cg.TypeScriptDeclarations{
		Globals: map[string]cg.DeclarationBinding{
			"runtime": {Value: "host"},
			"Signal":  {Type: "signal"},
		},
		Modules: map[string]map[string]cg.DeclarationBinding{
			"tools": {"Tool": {Type: "tool", Value: "?", Construct: "tool"}, "create": {Value: "?", Call: "tool"}},
		},
		Types: map[string]cg.DeclarationMembers{
			"host":   {Properties: map[string]string{"label": "string", "args": "string[]", "signal": "signal"}},
			"signal": {Methods: map[string]string{"check": "?"}},
			"tool":   {Methods: map[string]string{"add": "tool", "text": "string", "mixed": "?", "fetch": "Promise<string>"}},
		},
	}}}}
}

// +case=Receiver-only proofs use the declared base inside its root.
// A local override keeps its cross-file call and wins over that base.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationReceiverScope(t *testing.T) {
	const model = `import {Tool} from "tools"
export class Local extends Tool { text() {} }`
	const src = `import {Local} from "../lib/model"
export function use(x: Local) { x.text(); x.add() }`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, root := range []string{"app", "application"} {
			opts := declarationOptions()
			opts.Level = level
			opts.Admission = cg.AnalysisAdmission()
			local, app := root+"/lib/model.ts", root+"/src/main.tsx"
			opts.Components[0].TypeScriptProvider = func(_ context.Context, _ pkg.ReceiverProject, sites []pkg.MemberSite) (map[pkg.MemberSite]pkg.ReceiverType, error) {
				out := map[pkg.MemberSite]pkg.ReceiverType{}
				start := strings.Index(model, "Local")
				for _, site := range sites {
					if site.Path == app {
						out[site] = pkg.ReceiverType{Class: pkg.Location{Path: local, StartByte: start, EndByte: start + len("Local")}}
					}
				}
				return out, nil
			}
			g, report, err := cg.Analyze(t.Context(), "root", []cg.Document{{Path: app, Content: []byte(src)}, {Path: local, Content: []byte(model)}}, opts)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			for _, e := range g.Relations() {
				if e.Kind != cg.Calls || e.Location.Path != app {
					continue
				}
				n, _ := g.Node(e.Target)
				if n.Location.Path != local || n.QualifiedName != "Local.text" {
					t.Fatalf("%s %s: unexpected target %s", level, root, n.QualifiedName)
				}
				checkDependencyEvidence(t, g, e.ID)
				calls++
			}
			gap := false
			for _, d := range report.Gaps() {
				if d.Location.Path == app && d.Location.StartByte >= strings.Index(src, "x.add") {
					gap = true
				}
			}
			if calls != 1 || gap != (root != "app") {
				t.Errorf("%s %s: calls=%d diagnostics=%+v", level, root, calls, report.Gaps())
			}
		}
	}
}

// +case=External calls can return another receiver without publishing an
// external symbol. An independent argument and indexed result stay local.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationEnvironment(t *testing.T) {
	const model = `export class Row { save() {} }
export function make(): Row { return new Row() }`
	const use = `import {Tool as T, create} from 'tools'
import type * as lib from 'tools'
import {Row,make} from '../model'
export async function run(tool:T, other:lib.Tool, signal:Signal, host:typeof runtime, rows:Record<string,Row>) {
  runtime.label.trim()
  runtime.args.join('-').trim()
  runtime.signal.check()
  host.signal.check();
  (await tool.fetch()).trim()
  signal.check()
  tool.add(make()).add().text().trim()
  other.add().text().trim()
  new T().add().text().trim()
  create().add().text().trim()
  rows[tool.text()].save()
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, file := range []string{"app/index.ts", "app/index.tsx"} {
			opts := declarationOptions()
			opts.Level = level
			opts.Admission = cg.AnalysisAdmission()
			g, report, err := cg.Analyze(t.Context(), "decl", []cg.Document{{Path: "model.ts", Content: []byte(model)}, {Path: file, Content: []byte(use)}}, opts)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range report.Gaps() {
				t.Errorf("%s %s line %d %s %s", level, file, d.Location.Line, d.Message, d.Reason)
			}
			var calls []string
			for _, rel := range g.Relations() {
				if rel.Kind != cg.Calls || rel.Location.Path != file {
					continue
				}
				n, _ := g.Node(rel.Target)
				calls = append(calls, n.QualifiedName)
				checkDependencyEvidence(t, g, rel.ID)
			}
			slices.Sort(calls)
			if !slices.Equal(calls, []string{"Row.save", "make"}) {
				t.Errorf("calls %v", calls)
			}
			if level == analysis.O2 {
				counts := map[pkg.TargetOrigin]int{}
				for _, group := range report.Analysis.Resolutions {
					if group.Status == pkg.StatusResolved {
						counts[group.Origin] += group.Count
					}
				}
				if counts[pkg.OriginExternal] < 16 || counts[pkg.OriginBuiltin] < 7 {
					t.Errorf("origins %v", counts)
				}
			}
		}
	}
}

// +case=A wrapper passes the selected method's signature to its callback.
// The key alone cannot manufacture an edge to the selected method.
// +link=component://docs/frontend/typescript.md#声明环境
func TestIndexedCallbackContext(t *testing.T) {
	const model = `export class Row {save(){}}
export class Other {save(){}}
export class Source<T> { send(input:T){} alternative(input:Other){} }
export function dispatch(input:Row){}`
	const head = `import {select} from "tools"
import * as events from "../model"
import {Source,Row,Other} from "../model"
export function run(source:Source<Row>, key:string) {
`
	for _, tc := range []struct{ name, body, want string }{
		{"method", `select(source,"send").handle(x=>x.save())`, "Row.save"},
		{"alias", `const channel=select(source,'alternative'); channel.handle(x=>x.save())`, "Other.save"},
		{"namespace", `select(events,"dispatch").handle(x=>x.save())`, "Row.save"},
		{"shadowed namespace", `const events=source; select(events,"send").handle(x=>x.save())`, "Row.save"},
		{"annotation", `select(source,"send").handle((x:Other)=>x.save())`, "Other.save"},
		{"unknown key", `select(source,key).handle(x=>x.save())`, ""},
		{"shadowed factory", `const select=other; select(source,"send").handle(x=>x.save())`, ""},
		{"escaped key", `select(source,"s\u0065nd").handle(x=>x.save())`, ""},
		{"missing", `select(source,"unknown").handle(x=>x.save())`, ""},
		{"wrong slot", `select(source,"send").handle((x,y)=>y.save())`, ""},
		{"spread", `select(source,"send",...rest).handle(x=>x.save())`, ""},
		{"explicit", `select<Source<Row>,"send">(source,"send").handle(x=>x.save())`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				opts := declarationOptions()
				opts.Level = level
				env := opts.Components[0].TypeScriptDeclarations
				env.Modules["tools"]["select"] = cg.DeclarationBinding{Value: "?", Call: "channel", IndexedResult: true}
				env.Types["channel"] = cg.DeclarationMembers{
					Methods:    map[string]string{"handle": "this"},
					Parameters: map[string][]cg.DeclarationParameter{"handle": {{Type: "?", ReceiverArgument: true}}},
				}
				g, _, err := cg.Analyze(t.Context(), "callback", []cg.Document{
					{Path: "model.ts", Content: []byte(model)},
					{Path: "app/run.tsx", Content: []byte(head + tc.body + "\n}")},
				}, opts)
				if err != nil {
					t.Fatal(err)
				}
				var calls []string
				for _, rel := range g.Relations() {
					if rel.Kind == cg.Calls && rel.Location.Path == "app/run.tsx" {
						n, _ := g.Node(rel.Target)
						calls = append(calls, n.QualifiedName)
						checkDependencyEvidence(t, g, rel.ID)
					}
				}
				var want []string
				if tc.want != "" {
					want = []string{tc.want}
				}
				if !slices.Equal(calls, want) {
					t.Errorf("%s calls %v, want %q", level, calls, tc.want)
				}
			}
		})
	}
}

// +case=Each declaration has a project and lexical scope. Uncertain returns
// and unknown members do not license another step in a chain.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationEnvironmentBoundaries(t *testing.T) {
	const src = `import {Tool} from 'tools'
export function run(x: Tool) {
  x.mixed().afterMixed()
  x.missing()
  runtime.bad()
  runtime()
}
function shadow(runtime:unknown) { runtime.label.trim() }
function generic<Signal>(s:Signal) { s.check() }`
	for _, tc := range []struct {
		path, source string
		want         []string
	}{
		{"app/src/run.ts", src, []string{"afterMixed", "bad", "check", "label", "missing", "runtime", "trim"}},
		{"app/type.ts", "import type {create} from 'tools'; create().add().text().trim()", []string{"add", "text", "trim"}},
		{"app2/run.ts", "runtime.label.trim()", []string{"label", "runtime", "trim"}},
		{"app/run.js", "runtime.label.trim()", []string{"label", "runtime", "trim"}},
	} {
		_, r, err := cg.Analyze(t.Context(), "decl", []cg.Document{{Path: tc.path, Content: []byte(tc.source)}}, declarationOptions())
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range r.Gaps() {
			got = append(got, d.Message)
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s got %v want %v", tc.path, got, tc.want)
		}
	}
}

// +case=The declared result may be an instance of the base, the actual
// receiver, or the type parameter bound at this call. Only the latter two
// can reach a member defined exclusively by the local subclass.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationEnvironmentPropagation(t *testing.T) {
	const model = `import {Tool as Base} from 'tools'
 export class Parent extends Base { local() {} }
 export class Child extends Parent { override text(): Row { return new Row() } }
 export class Row { save() {} }`
	const use = `import {Child, Row} from './lib/model'
import {identity} from 'tools'
export function run(c:Child, row:Row, args:string[]){
  c.add().local()
  c.label("hello").text().save()
  c.label().trim()
  c.get<Row>().save()
  identity(row).save()
  identity<Child>(c).local()
  c.version.trim()
  c.makeBase().local()
  c.choice(1).local()
  c.label(...args).local()
  c.get().save()
  Child.add().local()
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, file := range []string{"app/use.ts", "app/use.tsx"} {
			opts := declarationOptions()
			opts.Level = level
			d := opts.Components[0].TypeScriptDeclarations
			d.Modules["tools"]["identity"] = cg.DeclarationBinding{Value: "?", Call: "?", Overloads: []cg.DeclarationSignature{{Min: 1, Max: 1, TypeParameter: 1, Identity: true, Result: "?"}}}
			d.Types["tool"] = cg.DeclarationMembers{Properties: map[string]string{"version": "string"}, Methods: map[string]string{"add": "this", "makeBase": "tool", "text": "string", "get": "?", "label": "?", "choice": "?"}, Overloads: map[string][]cg.DeclarationSignature{
				"get":    {{Min: 0, Max: 0, Result: "?", TypeParameter: 1}},
				"label":  {{Min: 0, Max: 0, Result: "string"}, {Min: 1, Max: 2, Result: "this"}},
				"choice": {{Min: 0, Max: 1, Result: "this"}, {Min: 1, Max: 2, Result: "tool"}},
			}}
			g, r, err := cg.Analyze(t.Context(), "propagation", []cg.Document{{Path: "app/lib/model.ts", Content: []byte(model)}, {Path: file, Content: []byte(use)}}, opts)
			if err != nil {
				t.Fatal(err)
			}
			want := map[int][]string{4: {"Parent.local"}, 5: {"Child.text", "Row.save"}, 7: {"Row.save"}, 8: {"Row.save"}, 9: {"Parent.local"}}
			got := map[int][]string{}
			for _, rel := range g.Relations() {
				if rel.Kind != cg.Calls || rel.Location.Path != file {
					continue
				}
				n, _ := g.Node(rel.Target)
				got[rel.Location.Line] = append(got[rel.Location.Line], n.QualifiedName)
				checkDependencyEvidence(t, g, rel.ID)
			}
			for n := range got {
				slices.Sort(got[n])
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s %s calls %v, want %v", level, file, got, want)
			}
			for _, gap := range r.Gaps() {
				if gap.Location.Path != file || gap.Location.Line < 11 {
					t.Errorf("%s %s line %d %s %s", level, gap.Location.Path, gap.Location.Line, gap.Message, gap.Reason)
				}
			}
		}
	}
}

// +case=External optional properties are visible on reads. A nullable key
// needs a guard before it can identify a local receiver through an index.
// +link=component://docs/frontend/typescript.md#声明环境
func TestOptionalDeclarationReads(t *testing.T) {
	const src = `import {type Tool, disabled} from "tools/api"
import {Row} from "../model"
export function run(tool:Tool, table:Record<string, Row>) {
  table[tool.key].save()
  if (tool.key) table[tool.key].save()
  tool.child?.label.trim()
  tool.data.unknown()
  tool.data()
  tool.missing
  table[disabled]?.save()
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level, opts.Admission = level, cg.AnalysisAdmission()
		env := opts.Components[0].TypeScriptDeclarations
		env.Modules["tools/api"] = map[string]cg.DeclarationBinding{
			"Tool": {Type: "tool"}, "disabled": {Value: "boolean"},
		}
		env.Types["tool"] = cg.DeclarationMembers{OptionalProperties: map[string]string{
			"key": "string", "child": "host", "data": "?",
		}}
		docs := []cg.Document{{Path: "model.ts", Content: []byte("export class Row { save() {} }")}, {Path: "app/use.ts", Content: []byte(src)}}
		g, report, err := cg.Analyze(t.Context(), "decl", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range report.Gaps() {
			got = append(got, d.Message)
		}
		slices.Sort(got)
		want := []string{"data", "save", "save", "unknown"}
		if level == analysis.O2 {
			want = []string{"data", "missing", "save", "save", "unknown"}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s diagnostics %+v", level, report.Gaps())
		}
		calls := 0
		for _, rel := range g.Relations() {
			if rel.Kind == cg.Calls {
				n, _ := g.Node(rel.Target)
				if n.QualifiedName != "Row.save" || rel.Location.Line != 5 {
					t.Errorf("unexpected call %s at %+v", n.QualifiedName, rel.Location)
				}
				checkDependencyEvidence(t, g, rel.ID)
				calls++
			}
		}
		if calls != 1 {
			t.Errorf("%s got %d calls", level, calls)
		}
	}
}

// +case=Only a proven option tag can recover a local call through an
// external result. Dynamic keys, spreads and conflicting tags stay unknown.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationLiteralOptions(t *testing.T) {
	const use = `import {pick} from "tools"
import {Row} from "../model"
export function run(rows:Record<string,Row>, flag:boolean, opts:any) {
  rows[pick(1, {rich:true}).label].save()
  rows[pick(1, {rich:true, mode:"plain"}).label].save()
  rows[pick(1, {rich:flag}).label].save()
  rows[pick(1, {...opts, rich:true}).label].save()
  rows[pick(1, {rich:true, [opts]:1}).label].save()
  rows[pick(1, {rich:true, mode:"raw"}).label].save()
  rows[pick(1, {rich:true, __proto__:opts}).label].save()
  rows[pick(1, opts).label].save()
  rows[pick(1, {rich:true, mode:opts}).label].save()
  rows[pick(1, {rich:true, m\u006fde:"raw"}).label].save()
}`
	rich := cg.DeclarationOption{Argument: 1, Property: "rich", Kind: "boolean", Value: "true", Required: true}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level = level
		opts.Admission = cg.AnalysisAdmission()
		opts.Components[0].TypeScriptDeclarations.Modules["tools"]["pick"] = cg.DeclarationBinding{Value: "?", Call: "?", Overloads: []cg.DeclarationSignature{
			{Min: 1, Max: 2, Result: "string", Options: []cg.DeclarationOption{{Argument: 1, Property: "rich", Kind: "boolean", Value: "false"}}},
			{Min: 2, Max: 2, Result: "host", Options: []cg.DeclarationOption{rich}},
			{Min: 2, Max: 2, Result: "?", Options: []cg.DeclarationOption{rich, {Argument: 1, Property: "mode", Kind: "string", Value: "raw", Required: true}}},
		}}
		g, report, err := cg.Analyze(t.Context(), "options", []cg.Document{{Path: "model.ts", Content: []byte("export class Row { save() {} }")}, {Path: "app/index.ts", Content: []byte(use)}}, opts)
		if err != nil {
			t.Fatal(err)
		}
		var calls []int
		for _, rel := range g.Relations() {
			if rel.Kind == cg.Calls {
				n, _ := g.Node(rel.Target)
				if n.QualifiedName != "Row.save" {
					t.Errorf("unexpected call %s", n.QualifiedName)
				}
				calls = append(calls, rel.Location.Line)
				checkDependencyEvidence(t, g, rel.ID)
			}
		}
		slices.Sort(calls)
		if !slices.Equal(calls, []int{4, 5}) {
			t.Errorf("%s calls %v", level, calls)
		}
		for _, diag := range report.Gaps() {
			if diag.Location.Line < 6 {
				t.Errorf("%s line %d %s", level, diag.Location.Line, diag.Message)
			}
		}
	}
}

// +case=An annotated implementation and a direct argument use the same
// external contract. Unknown slots and explicit annotations stay independent.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationContextParameters(t *testing.T) {
	const src = `import {type Task, install, registry} from "tools"
import {Row} from "../model"
export function use(rows: Record<string,Row>) {
 const task: Task = { run: (other, event) => rows[event.label].save() }
 install({ run(other, event) { rows[event.label].save() } })
 registry.set({ run: (other, event) => rows[event.label].save() })
 install({ run() {}, nested: { notify: event => rows[event.label].save() } })
 const invoke = (task: Task) => task.nested?.notify?.(runtime)
 install({ run: (other, event) => rows[other.label].save() })
 install({ run: (other, event: number) => rows[event.label].save() })
 const detached = { run: (other, event) => rows[event.label].save() }
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level = level
		opts.Admission = cg.AnalysisAdmission()
		d := opts.Components[0].TypeScriptDeclarations
		d.Types["task"] = cg.DeclarationMembers{
			Methods:            map[string]string{"run": "?"},
			Parameters:         map[string][]cg.DeclarationParameter{"run": {{Type: "?"}, {Type: "host"}}},
			OptionalProperties: map[string]string{"nested": "hooks"},
		}
		d.Types["hooks"] = cg.DeclarationMembers{
			OptionalProperties: map[string]string{"notify": "?"},
			Parameters:         map[string][]cg.DeclarationParameter{"notify": {{Type: "host"}}},
		}
		params := []cg.DeclarationParameter{{Type: "task"}}
		d.Types["registry"] = cg.DeclarationMembers{Methods: map[string]string{"set": "?"}, Parameters: map[string][]cg.DeclarationParameter{"set": params}}
		d.Modules["tools"]["registry"] = cg.DeclarationBinding{Value: "registry"}
		d.Modules["tools"]["Task"] = cg.DeclarationBinding{Type: "task"}
		d.Modules["tools"]["install"] = cg.DeclarationBinding{Value: "?", Call: "?", Parameters: params}
		docs := []cg.Document{{Path: "model.ts", Content: []byte("export class Row { save() {} }")}, {Path: "app/use.ts", Content: []byte(src)}}
		g, report, err := cg.Analyze(t.Context(), "context", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		var calls []int
		for _, r := range g.Relations() {
			if r.Kind != cg.Calls {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.QualifiedName != "Row.save" {
				t.Errorf("unexpected call %s", n.QualifiedName)
			}
			checkDependencyEvidence(t, g, r.ID)
			calls = append(calls, r.Location.Line)
		}
		slices.Sort(calls)
		if !slices.Equal(calls, []int{4, 5, 6, 7}) {
			t.Errorf("%s calls %v", level, calls)
		}
		for _, diag := range report.Gaps() {
			if diag.Location.Line < 9 {
				t.Errorf("%s line %d %s %s", level, diag.Location.Line, diag.Message, diag.Reason)
			}
		}
	}
}

// +case=A required member and a call can both yield nullable values.
// Only a proven key can reach the local method through a record.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationNullableResults(t *testing.T) {
	const use = `import {lookup, type Tool} from "tools"
import {Row} from "../model"
export function run(tool: Tool, table: Record<string,Row>) {
  table[tool.key].save()
  if (tool.key != null) table[tool.key].save()
  const key = lookup()
  table[key].save()
  if (key) table[key].save()
  tool.next?.label.trim()
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level, opts.Admission = level, cg.AnalysisAdmission()
		d := opts.Components[0].TypeScriptDeclarations
		d.Types["tool"] = cg.DeclarationMembers{Properties: map[string]string{"key": "Nullable<string>", "next": "Nullable<host>"}}
		d.Modules["tools"]["lookup"] = cg.DeclarationBinding{Value: "?", Call: "Nullable<string>"}
		docs := []cg.Document{{Path: "model.ts", Content: []byte("export class Row { save() {} }")}, {Path: "app/use.ts", Content: []byte(use)}}
		g, report, err := cg.Analyze(t.Context(), "nullable", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		var calls, gaps []int
		for _, r := range g.Relations() {
			if r.Kind != cg.Calls {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.QualifiedName != "Row.save" {
				t.Errorf("unexpected call %s", n.QualifiedName)
			}
			checkDependencyEvidence(t, g, r.ID)
			calls = append(calls, r.Location.Line)
		}
		for _, gap := range report.Gaps() {
			gaps = append(gaps, gap.Location.Line)
		}
		slices.Sort(calls)
		slices.Sort(gaps)
		if !slices.Equal(calls, []int{5, 8}) || !slices.Equal(gaps, []int{4, 7}) {
			t.Errorf("%s calls %v, diagnostics %+v", level, calls, report.Gaps())
		}
	}
}

// +case=A renamed external contract survives a barrel. A local argument and
// the result of a repository index lookup still have repository targets.
// +link=component://docs/frontend/typescript.md#声明环境
func TestForwardedDeclarations(t *testing.T) {
	const bridge = `import {create as factory} from 'tools'
export {factory as build}
export type {Tool as Client, create as Creator} from 'tools'`
	const main = `import {build as make, type Client, type Creator} from './api'
export type Factory = typeof Creator
import {Row, input} from './model/items'
export function run(a:Client, b:import('./api').Client, rows:Record<string,Row>) {
   a.text().trim()
   b.text().trim()
   rows[make().add(input()).text()].save()
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level = level
		g, r, err := cg.Analyze(t.Context(), "forwarded", []cg.Document{
			{Path: "app/bridge.ts", Content: []byte(bridge)},
			{Path: "app/api.ts", Content: []byte(`export * from './bridge'`)},
			{Path: "app/model/items.ts", Content: []byte(`export class Row { save(){} } export function input(){return 1}`)},
			{Path: "app/run.tsx", Content: []byte(main)},
		}, opts)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Gaps()) != 0 {
			t.Errorf("%s: %+v", level, r.Gaps())
		}
		var calls []string
		for _, rel := range g.Relations() {
			if rel.Kind == cg.Calls {
				n, _ := g.Node(rel.Target)
				calls = append(calls, n.QualifiedName)
				checkDependencyEvidence(t, g, rel.ID)
			}
		}
		slices.Sort(calls)
		if !slices.Equal(calls, []string{"Row.save", "input"}) {
			t.Errorf("%s calls %v", level, calls)
		}
	}
}

func TestForwardedDeclarationBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, api, use string }{
		{"conflict", `export * from './a'; export * from './b'`, `make().text()`},
		{"type only", `export type {make} from './a'`, `make().text()`},
		{"missing", `export {absent as make} from 'tools'`, `make().text()`},
		{"local wins", `export * from './a'; export function make(){return 0}`, `make().text()`},
		{"shadow", `export * from './a'`, `const make=()=>0; make().text()`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := declarationOptions()
			opts.Components[0].TypeScriptDeclarations.Modules["other"] = map[string]cg.DeclarationBinding{"create": {Value: "?", Call: "tool"}}
			_, r, err := cg.Analyze(t.Context(), "boundaries", []cg.Document{
				{Path: "app/a.ts", Content: []byte(`export {create as make} from 'tools'`)},
				{Path: "app/b.ts", Content: []byte(`export {create as make} from 'other'`)},
				{Path: "app/api.ts", Content: []byte(tc.api)},
				{Path: "app/main.ts", Content: []byte(`import {make} from './api'; export function run(){` + tc.use + `}`)},
			}, opts)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range r.Gaps() {
				if d.Location.Path == "app/main.ts" && d.Message == "text" {
					return
				}
			}
			t.Fatalf("unexpected receiver resolution: %+v", r.Gaps())
		})
	}
}

// +case=An external tag selects a branch at the guarded load only. The
// selected field can supply the key for an independent repository call.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationUnionNarrowing(t *testing.T) {
	const use = `import type {Row} from '../model'
import {read} from 'tools'
export function run(rows: Record<string, Row>) {
  const result = read()
  if (result.kind === "ok") {
    rows[result.key].save()
  } else {
    result.message.trim()
  }
  rows[result.key].save()
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level = level
		opts.Admission = cg.AnalysisAdmission()
		env := opts.Components[0].TypeScriptDeclarations
		env.Modules["tools"]["read"] = cg.DeclarationBinding{Value: "?", Call: "result"}
		env.Types["result"] = cg.DeclarationMembers{Properties: map[string]string{"kind": "string"}, Variants: []string{"ok", "failed"}}
		env.Types["ok"] = cg.DeclarationMembers{Properties: map[string]string{"kind": "string", "key": "string"}, Literals: map[string]string{"kind": "ok"}}
		env.Types["failed"] = cg.DeclarationMembers{Properties: map[string]string{"kind": "string", "message": "string"}, Literals: map[string]string{"kind": "failed"}}
		g, report, err := cg.Analyze(t.Context(), "decl", []cg.Document{
			{Path: "model.ts", Content: []byte("export class Row { save() {} }")},
			{Path: "app/index.ts", Content: []byte(use)},
		}, opts)
		if err != nil {
			t.Fatal(err)
		}
		// O1 follows the call. O2 also reports the unbound property read.
		var gaps []string
		for _, d := range report.Gaps() {
			if d.Location.Line != 10 {
				t.Errorf("%s: unexpected diagnostic %+v", level, d)
			}
			gaps = append(gaps, d.Message)
		}
		want := []string{"save"}
		if level == analysis.O2 {
			want = []string{"key", "save"}
		}
		slices.Sort(gaps)
		if !slices.Equal(gaps, want) {
			t.Errorf("%s: unexpected diagnostics %+v", level, report.Gaps())
		}
		calls := g.RelationsFrom(g.Find("app/index.ts", cg.Function, "run")[0].ID, cg.Calls)
		if len(calls) != 1 || calls[0].Location.Line != 6 {
			t.Fatalf("%s: calls %+v", level, calls)
		}
		if target, ok := g.Node(calls[0].Target); !ok || target.QualifiedName != "Row.save" {
			t.Errorf("%s: target %+v", level, target)
		}
		checkDependencyEvidence(t, g, calls[0].ID)
	}
}

// +case=An external carrier can expose a local type without supplying
// a repository endpoint. Every call must keep its own receiver substitution.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationReceiverResults(t *testing.T) {
	const model = `export class Row {save(){}}
export class Other {save(){}}`
	const head = `import {Pair} from "tools"
import {Row, Other} from "../model"
type Swap<T> = Pair<Other,T>
function wrap<T>(x:T):Pair<Other,T> {throw 0}
export async function run(p:Pair<Row,Other>,q:Pair<Other,Row>,s:Swap<Row>){
`
	for _, tc := range []struct{ name, body, want string }{
		{"direct", "p.item.save()", "Other.save"},
		{"destructure", "const {item}=q; item.save()", "Row.save"},
		{"alias", "s.item.save()", "Row.save"},
		{"nested", "wrap<Row>(unknown).item.save()", "Row.save"},
		{"inferred", "wrap(p.item).item.save()", "Other.save"},
		{"constructor", "new Pair<Row,Other>().item.save()", "Other.save"},
		{"optional", "q.first?.save()", "Other.save"},
		{"nullable", "p.read()?.save()", "Other.save"},
		{"promise", "(await p.load()).save()", "Row.save"},
		{"array", "q.values[0].save()", "Row.save"},
		{"method slot", "p.read<Row>()?.save()", "Other.save"},
		{"context", "const box:Pair<Row,(x:Other)=>void>={item:x=>x.save()}", "Other.save"},
		{"owner", "class Sub<T> extends Pair<T,Other>{}; const value:Sub<Row>=missing; value.item.save()", ""},
		{"missing", "const x:Pair<Row,Missing>=missing; x.item.save()", ""},
		{"bare", "const x:Pair=missing; x.item.save()", ""},
		{"shadow", "{class Pair<A,B>{item:Row}; const x:Pair<Row,Other>=missing; x.item.save()}", "Row.save"},
		{"old summary", "p.item.save()", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				opts := declarationOptions()
				opts.Level = level
				env := opts.Components[0].TypeScriptDeclarations
				env.Modules["tools"]["Pair"] = cg.DeclarationBinding{Type: "pair", Value: "?", Construct: "pair"}
				slots := map[string]cg.DeclarationProjection{"item": {TypeParameter: 2}, "first": {TypeParameter: 1}, "values": {TypeParameter: 2}, "read": {TypeParameter: 2, Nullable: true}, "load": {TypeParameter: 1}}
				if tc.name == "old summary" {
					slots = nil
				}
				env.Types["pair"] = cg.DeclarationMembers{Properties: map[string]string{"item": "?", "values": "?[]"}, OptionalProperties: map[string]string{"first": "?"}, Methods: map[string]string{"read": "?", "load": "Promise<?>"}, ReceiverResults: slots}
				g, _, err := cg.Analyze(t.Context(), "receiver", []cg.Document{{Path: "model.ts", Content: []byte(model)}, {Path: "app/run.tsx", Content: []byte(head + tc.body + "\n}")}}, opts)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, rel := range g.Relations() {
					if rel.Location.Path != "app/run.tsx" || rel.Kind != cg.Calls {
						continue
					}
					n, _ := g.Node(rel.Target)
					if n.Name == "wrap" {
						continue
					}
					got = append(got, n.QualifiedName)
					checkDependencyEvidence(t, g, rel.ID)
				}
				var want []string
				if tc.want != "" {
					want = []string{tc.want}
				}
				if !slices.Equal(got, want) {
					t.Errorf("%s got %v want %v", level, got, want)
				}
			}
		})
	}
}

// +case=An external collection supplies the key of a local record.
// Only the record lookup has evidence for the repository method.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDeclarationCollectionCallbacks(t *testing.T) {
	const model = `export class Row { save() {} }
export class Key { open() {} }`
	const head = `import {Row, Key} from "../model"
import {result} from "tools"
export async function run(table:Record<string,Row>, local:Map<Key,Row>){
`
	for _, tc := range []struct{ name, body, want string }{
		{"spread", "[...result.rows.values()].map(r => table[r.id].save())", "Row.save"},
		{"await", "const rows = await result.load(); [...rows.values()].map(r => table[r.id].save())", "Row.save"},
		{"set", "result.group.forEach(r => table[r.id].save())", "Row.save"},
		{"readonly set", "for (const r of result.all) table[r.id].save()", "Row.save"},
		{"map value", "result.rows.forEach(r => table[r.id].save())", "Row.save"},
		{"map key", "result.rows.forEach((r,k) => table[k].save())", "Row.save"},
		{"guarded", "const rows = result.maybe; if (rows) rows.forEach(r => table[r.id].save())", "Row.save"},
		{"local value", "local.forEach(r => r.save())", "Row.save"},
		{"local key", "local.forEach((r,k) => k.open())", "Key.open"},
		{"shadowed type", "interface Map<K,V>{ forEach(f:unknown):void }; const rows:Map<Key,Row>=other; rows.forEach(r => r.save())", "run.Map.forEach"},
		{"wrong slot", "result.rows.forEach((r,k) => table[k.id].save())", ""},
		{"opaque", "result.unknown.forEach(r => table[r.id].save())", ""},
		{"shadow", "const result = other; result.rows.forEach(r => table[r.id].save())", ""},
		{"external only", "[...result.rows.values()].map(r => r.save())", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
				for _, path := range []string{"app/use.ts", "app/use.tsx"} {
					opts := declarationOptions()
					opts.Level = level
					env := opts.Components[0].TypeScriptDeclarations
					env.Modules["tools"]["result"] = cg.DeclarationBinding{Value: "result"}
					env.Types["result"] = cg.DeclarationMembers{
						Properties: map[string]string{"rows": "Map<string,Row>", "group": "Set<Row>", "all": "ReadonlySet<Row>", "unknown": "?", "maybe": "Nullable<Map<string,Row>>"},
						Methods:    map[string]string{"load": "Promise<ReadonlyMap<string,Row>>"},
					}
					env.Types["Row"] = cg.DeclarationMembers{Properties: map[string]string{"id": "string"}, Methods: map[string]string{"save": "?"}}
					g, _, err := cg.Analyze(t.Context(), "collections", []cg.Document{
						{Path: "model.ts", Content: []byte(model)}, {Path: path, Content: []byte(head + tc.body + "\n}")},
					}, opts)
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, rel := range g.Relations() {
						if rel.Location.Path == path && rel.Kind == cg.Calls {
							n, _ := g.Node(rel.Target)
							got = append(got, n.QualifiedName)
							if n.Location.Path == "model.ts" {
								checkDependencyEvidence(t, g, rel.ID)
							}
						}
					}
					var want []string
					if tc.want != "" {
						want = []string{tc.want}
					}
					if !slices.Equal(got, want) {
						t.Errorf("%s %s got %v want %q", level, path, got, tc.want)
					}
				}
			}
		})
	}
}
