package semantics_test

import (
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=An inline callback keeps the enclosing caller, a returned closure owns
// its invocation, and a catch parameter shadows the imported tag only locally.
// +link=component://docs/frontend/javascript.md#模块绑定
func TestTSCallTaggedCallbackOwners(t *testing.T) {
	const src = "import {tag} from '../lib/tag'; export function run() { try {} catch (tag) { tag() } queue(() => tag`now`); return () => tag`later` }"
	for _, ext := range []string{".ts", ".tsx", ".js"} {
		path := "app/use" + ext
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			docs := []cg.Document{
				{Path: path, Content: []byte(src)},
				{Path: "lib/tag" + ext, Content: []byte("export function tag(parts) {}")},
			}
			g, _, err := cg.Analyze(t.Context(), "owners", docs, cg.Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"tag`now`": "run", "tag`later`": "run.=>"}
			for _, r := range g.Relations() {
				if r.Kind != cg.Calls || r.Location.Path != path {
					continue
				}
				owner, _ := g.Node(r.Source)
				target, _ := g.Node(r.Target)
				site := src[r.Location.StartByte:r.Location.EndByte]
				if caller, ok := want[site]; !ok || caller != owner.QualifiedName || target.Name != "tag" || target.Location.Path != "lib/tag"+ext || r.Confidence != cg.Exact {
					t.Fatalf("%s %s %q: %s -> %s %+v", path, level, site, owner.QualifiedName, target.QualifiedName, r)
				}
				checkDependencyEvidence(t, g, r.ID)
				delete(want, site)
			}
			if len(want) > 0 {
				t.Fatalf("%s %s missing calls %v", path, level, want)
			}
		}
	}
}

// +case=An unrelated import must neither revoke the eligible consumer's
// declaration nor acquire access via a guessed virtual file path.
// +link=component://docs/frontend/typescript.md#声明环境
func TestTSCallMixedSummaryScopes(t *testing.T) {
	const use = `import {Row} from "../lib/model"
import {data} from "tools"
export function run(rows:Record<string, Row>){data.rows.forEach((r,k)=>{rows[r.key].save();rows[k.key].save()})}`
	const model = "export class Row {save(){}}"
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level = level
		env := opts.Components[0].TypeScriptDeclarations
		env.Modules["tools"]["data"] = cg.DeclarationBinding{Value: "data"}
		env.Types["data"] = cg.DeclarationMembers{Properties: map[string]string{"rows": "ReadonlyMap<string,external>"}}
		env.Types["external"] = cg.DeclarationMembers{Properties: map[string]string{"key": "string"}}
		docs := []cg.Document{
			{Path: "lib/model.ts", Content: []byte(model)},
			{Path: "app/use.ts", Content: []byte(use)},
			{Path: "other/extra.ts", Content: []byte(use)},
			{Path: "app/extra.js", Content: []byte(`import {data} from "tools"; import {Row} from "../lib/model"; export function run(){const rows={a:new Row()}; data.rows.forEach((r,k)=>rows[r.key].save())}`)},
			{Path: "app/private.ts", Content: []byte(`import {data} from "/node_modules/.codegraph/0.d.ts"; import {Row} from "../lib/model"; export function run(rows:Record<string,Row>){data.rows.forEach((r,k)=>rows[r.key].save())}`)},
		}
		// A direct package key can already satisfy Record's domain without
		// a declaration. Only the typed callback distinguishes the summary.
		plain, _, err := cg.Analyze(t.Context(), "plain", append(docs, cg.Document{Path: "other/direct.ts", Content: []byte(`import {data} from "tools"; import {Row} from "../lib/model"; export function run(rows:Record<string,Row>){rows[data.key].save()}`)}), cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		opaque := 0
		for _, r := range plain.Relations() {
			if r.Kind != cg.Calls {
				continue
			}
			n, _ := plain.Node(r.Target)
			if n.QualifiedName != "Row.save" {
				continue
			}
			if r.Location.Path != "other/direct.ts" {
				t.Fatalf("%s unexpected untyped callback %+v", level, r)
			}
			opaque++
		}
		if opaque != 1 {
			t.Fatalf("%s got %d opaque-key calls", level, opaque)
		}
		g, _, err := cg.Analyze(t.Context(), "mixed", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		for _, r := range g.Relations() {
			if r.Kind != cg.Calls {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.QualifiedName != "Row.save" {
				continue
			}
			if r.Location.Path != "app/use.ts" || string(use[r.Location.StartByte:r.Location.EndByte]) != "rows[r.key].save()" {
				t.Fatalf("%s unexpected summary use %+v", level, r)
			}
			checkDependencyEvidence(t, g, r.ID)
			calls++
		}
		if calls != 1 {
			t.Fatalf("%s got %d calls to Row.save", level, calls)
		}
	}
}

// +case=One exact repository import does not grant that target to a
// different consumer or revoke its external declaration. An empty override
// still vetoes the affected occurrence on a rebuild.
// +link=component://docs/frontend/typescript.md#声明环境
func TestTSCallMixedImportMapping(t *testing.T) {
	const code = `import {create} from "tools"; export function run(){create().text()}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level = level
		local := cg.Document{Path: "app/local.ts", Content: []byte(code)}
		docs := []cg.Document{local, {Path: "app/external.ts", Content: []byte(code)}, {Path: "model/impl.ts", Content: []byte("class Tool { text(){} }; export function create(): Tool {return new Tool()}")}}
		b, _, err := buildTestBuilder(t.Context(), "imports", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		facts, err := b.Extract(t.Context(), local)
		if err != nil {
			t.Fatal(err)
		}
		for _, mapped := range []bool{true, false, true} {
			imp := cg.ImportResolution{Document: local.Path, Import: facts.Imports[0], Confidence: cg.Exact}
			if mapped {
				imp.Targets = []string{"model/impl.ts"}
			}
			ctx := opts
			ctx.Imports = []cg.ImportResolution{imp}
			if err := b.SetInputs(ctx.Components, ctx.Imports); err != nil {
				t.Fatal(err)
			}
			g, report, err := b.Analyze(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range report.Gaps() {
				if d.Location.Path == "app/external.ts" {
					t.Fatalf("%s external lost: %+v", level, d)
				}
			}
			want := map[string]bool{}
			if mapped {
				want["create"] = true
				want["Tool.text"] = true
			}
			for _, r := range g.Relations() {
				if r.Kind != cg.Calls || r.Location.Path == "model/impl.ts" {
					continue
				}
				n, _ := g.Node(r.Target)
				if r.Location.Path != local.Path || !want[n.QualifiedName] {
					t.Fatalf("%s unexpected %+v", level, r)
				}
				checkDependencyEvidence(t, g, r.ID)
				delete(want, n.QualifiedName)
			}
			if len(want) > 0 {
				t.Fatalf("%s missing %v", level, want)
			}
		}
	}
}

// +case=Globals follow each reference's language, scope and lexical
// binding, including when more than one consumer uses the same spelling.
// +link=component://docs/frontend/typescript.md#声明环境
func TestTSCallMixedGlobals(t *testing.T) {
	const src = `import {Row} from "../lib/model"
export function use(table:Record<string,Row>){
 data.rows.forEach(r=>table[r.key].save())
 {const data=missing; data.rows.forEach(r=>table[r.key].save())}
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level = level
		d := opts.Components[0].TypeScriptDeclarations
		d.Globals["data"] = cg.DeclarationBinding{Value: "host"}
		d.Types["host"] = cg.DeclarationMembers{Properties: map[string]string{"rows": "Map<string,external>"}}
		d.Types["external"] = cg.DeclarationMembers{Properties: map[string]string{"key": "string"}}
		docs := []cg.Document{
			{Path: "app/use.tsx", Content: []byte(src)},
			{Path: "outside/other.ts", Content: []byte(src)},
			{Path: "app/extra.js", Content: []byte("export const other=data")},
			{Path: "lib/model.ts", Content: []byte("export class Row {save(){}}")},
		}
		g, _, err := cg.Analyze(t.Context(), "global", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, r := range g.Relations() {
			if r.Kind != cg.Calls {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.QualifiedName != "Row.save" {
				continue
			}
			if r.Location.Path != "app/use.tsx" || r.Location.Line != 3 {
				t.Fatalf("%s unexpected call %+v", level, r)
			}
			checkDependencyEvidence(t, g, r.ID)
			count++
		}
		if count != 1 {
			t.Fatalf("%s got %d global calls", level, count)
		}
	}
}

// +case=Only a uniquely supported SDK result can feed a key read.
// Changing declaration order must preserve both the valid alias and
// every conflicting, dynamic or recovered result's lack of evidence.
// +link=component://docs/frontend/typescript.md#声明环境
func TestTSCallSummaryOverloadConflicts(t *testing.T) {
	const src = `import {pick,identity,fixed} from "tools"
import {Row} from "../lib/model"
export function use(rows:Record<string,Row>, mode:string, input:any, args:any[], flag:boolean){
 const known=pick(1,{rich:true,mode:"plain"})
 rows[known.label].save()
 const clash=pick(1,{rich:true,mode:"raw"})
 rows[clash.label].save()
 rows[pick(1,{rich:true,mode}).label].save()
 rows[pick(1,{rich:true,mode:mode}).label].save()
 rows[pick(1,{rich:true,mode:input}).label].save()
 rows[pick(1,{rich:true,mode:null}).label].save()
 rows[pick(1,{rich:true,mode:undefined}).label].save()
 rows[pick(1,{}).label].save()
 rows[pick().label].save()
 rows[pick(...args).label].save()
 rows[identity(known).label].save()
 rows[identity(pick(1,{rich:true,mode:"raw"})).label].save()
 rows[identity(clash).label].save()
 rows[fixed(clash).label].save()
 rows[(flag?clash:clash).label].save()
 rows[(clash??clash).label].save()
 rows[(clash||clash).label].save()
 rows[({v:clash,unused:known}).v.label].save()
 rows[([clash,known] as const)[0].label].save()
 let x=known; x=clash; rows[x.label].save()
 const {label}=clash; rows[label].save()
 rows[(flag?known:known).label].save()
 rows[(known??known).label].save()
 rows[(known||known).label].save()
 rows[({v:known,unused:clash}).v.label].save()
 rows[([known,clash] as const)[0].label].save()
 let y=known; y=clash; y=known; rows[y.label].save()
 let z=known; if(flag) z=clash; rows[z.label].save()
 const next=clash; rows[next.label].save()
 rows[known.label].save()
 rows[({...clash}).label].save()
 rows[({...known}).label].save()
 rows[({...{v:clash}}).v.label].save()
 rows[({...{v:known}}).v.label].save()
 rows[({unused:clash,...{v:known}}).v.label].save()
 rows[({unused:known,...{v:clash}}).v.label].save()
 rows[({...{unused:clash},...{v:known}}).v.label].save()
 rows[({...{unused:known},...{v:clash}}).v.label].save()
 rows[({...{v:clash},...{v:known}}).v.label].save()
 rows[({...{v:known},...{v:clash}}).v.label].save()
}`
	rich := cg.DeclarationOption{Argument: 1, Property: "rich", Kind: "boolean", Value: "true", Required: true}
	host := cg.DeclarationSignature{Min: 2, Max: 2, Result: "host", Options: []cg.DeclarationOption{rich}}
	raw := cg.DeclarationSignature{Min: 2, Max: 2, Result: "?", Options: []cg.DeclarationOption{rich, {Argument: 1, Property: "mode", Kind: "string", Value: "raw", Required: true}}}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, group := range [][]cg.DeclarationSignature{{host, raw}, {raw, host}} {
			opts := declarationOptions()
			opts.Level = level
			tools := opts.Components[0].TypeScriptDeclarations.Modules["tools"]
			tools["pick"] = cg.DeclarationBinding{Value: "?", Call: "?", Overloads: group}
			tools["identity"] = cg.DeclarationBinding{Value: "?", Call: "?", Overloads: []cg.DeclarationSignature{{Min: 1, Max: 1, Result: "?", TypeParameter: 1, Identity: true}}}
			tools["fixed"] = cg.DeclarationBinding{Value: "?", Call: "host"}
			g, _, err := cg.Analyze(t.Context(), "options", []cg.Document{{Path: "app/use.ts", Content: []byte(src)}, {Path: "lib/model.ts", Content: []byte("export class Row{save(){}}")}}, opts)
			if err != nil {
				t.Fatal(err)
			}
			want := map[int]bool{5: true, 16: true, 19: true, 27: true, 28: true, 29: true, 30: true, 31: true, 32: true, 35: true, 37: true, 39: true, 40: true, 42: true, 44: true}
			for _, r := range g.Relations() {
				if r.Kind != cg.Calls {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.QualifiedName != "Row.save" || !want[r.Location.Line] {
					t.Errorf("%s unexpected target %s at line %d", level, n.QualifiedName, r.Location.Line)
				}
				checkDependencyEvidence(t, g, r.ID)
				delete(want, r.Location.Line)
			}
			if len(want) != 0 {
				t.Errorf("%s first %s missing %v", level, group[0].Result, want)
			}
		}
	}
}

// +case=The receiver argument is defined for Pair itself. Access through
// a subclass, even via a copy or binding element, cannot borrow its slot.
// +link=component://docs/frontend/typescript.md#声明环境
func TestTSCallProjectedOwner(t *testing.T) {
	const src = `import {Pair} from "tools"
 import {Row} from "../lib/model"
 class Sub<T> extends Pair<T,Row>{}
 export function use(s:Sub<string>,direct:Pair<string,Row>){
 direct.item.save()
 s["item"].save()
 const alias=s.item;alias.save()
 const {item}=s;item.save()
 s.read().save()
 }`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level = level
		env := opts.Components[0].TypeScriptDeclarations
		env.Modules["tools"]["Pair"] = cg.DeclarationBinding{Value: "?", Type: "pair", Construct: "pair"}
		env.Types["pair"] = cg.DeclarationMembers{Properties: map[string]string{"item": "?"}, Methods: map[string]string{"read": "?"}, ReceiverResults: map[string]cg.DeclarationProjection{"item": {TypeParameter: 2}, "read": {TypeParameter: 2}}}
		g, _, err := cg.Analyze(t.Context(), "owners", []cg.Document{{Path: "app/use.ts", Content: []byte(src)}, {Path: "lib/model.ts", Content: []byte("export class Row {save(){}}")}}, opts)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		for _, r := range g.Relations() {
			if r.Kind != cg.Calls {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.QualifiedName != "Row.save" || r.Location.Line != 5 {
				t.Fatalf("%s unexpected result %+v", level, r)
			}
			calls++
			checkDependencyEvidence(t, g, r.ID)
		}
		if calls != 1 {
			t.Fatalf("%s got %d calls", level, calls)
		}
	}
}

// +case=Only the scoped library supplies a typed callback key. The model
// Row never denotes the repository class, even after rebinding the snapshot.
// +link=component://docs/frontend/typescript.md#声明环境
func TestTSCallSummaryScope(t *testing.T) {
	const src = `import {Row} from "../lib/model"
import {data} from "tools"
export function run(table:Record<string,Row>){
 data.rows.forEach((r,k)=>{table[r.key].save();table[k.key].save();r.save()})
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := declarationOptions()
		opts.Level = level
		env := opts.Components[0].TypeScriptDeclarations
		env.Modules["tools"]["data"] = cg.DeclarationBinding{Value: "data"}
		env.Types["data"] = cg.DeclarationMembers{Properties: map[string]string{"rows": "ReadonlyMap<string,Row>"}}
		env.Types["Row"] = cg.DeclarationMembers{Properties: map[string]string{"key": "string"}, Methods: map[string]string{"save": "?"}}
		doc := cg.Document{Path: "app/use.ts", Content: []byte(src)}
		docs := []cg.Document{doc, {Path: "lib/model.ts", Content: []byte("export class Row { save(){} }")}}
		b, _, err := buildTestBuilder(t.Context(), "scoped", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		check := func(g *cg.Graph, want int) {
			t.Helper()
			for _, r := range g.Relations() {
				if r.Kind != cg.Calls || r.Location.Path != doc.Path {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.QualifiedName != "Row.save" || src[r.Location.StartByte:r.Location.EndByte] != "table[r.key].save()" {
					t.Fatalf("%s unexpected call %+v", level, r)
				}
				checkDependencyEvidence(t, g, r.ID)
				want--
			}
			if want != 0 {
				t.Fatalf("%s call count differs by %d", level, want)
			}
		}
		check(b.Result(), 1)
		facts, err := b.Extract(t.Context(), doc)
		if err != nil {
			t.Fatal(err)
		}
		reset := func(context cg.Options, want int) {
			t.Helper()
			if err := b.SetInputs(context.Components, context.Imports); err != nil {
				t.Fatal(err)
			}
			g, _, err := b.Analyze(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			check(g, want)
		}
		other := opts.Components[0]
		other.Root = "application"
		reset(cg.Options{Components: []cg.Component{other}}, 0)
		reset(cg.Options{Components: opts.Components, Imports: []cg.ImportResolution{{Document: doc.Path, Import: facts.Imports[1], Confidence: cg.Exact}}}, 0)
		reset(opts, 1)
	}
}

// +case=A field on every branch retains both source declarations. A
// callable property, a missing branch or a readonly writer cannot do so.
func TestTSCallStaticProperties(t *testing.T) {
	const src = `import {A,B} from "../lib/model"
export function run(x:A|B) { x.id; x.id="ok"; x.a; x.fn(); x.fn; x.locked="x" }`
	const model = `export interface A {id:string; a:number; fn:()=>void; readonly locked:string}
export interface B {id:string; fn:()=>void; locked:string}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "static", []cg.Document{{Path: "app/use.ts", Content: []byte(src)}, {Path: "lib/model.ts", Content: []byte(model)}}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{"reads A.id": true, "reads B.id": true, "writes A.id": true, "writes B.id": true}
		for _, r := range g.Relations() {
			if r.Location.Path != "app/use.ts" || r.Kind != cg.Reads && r.Kind != cg.Writes && r.Kind != cg.Calls {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.Location == nil || n.Location.Path != "lib/model.ts" {
				continue
			}
			k := string(r.Kind) + " " + n.QualifiedName
			if !want[k] || r.Confidence != cg.Constrained {
				t.Fatalf("%s unexpected %s %+v", level, k, r)
			}
			delete(want, k)
			checkDependencyEvidence(t, g, r.ID)
		}
		if len(want) > 0 {
			t.Fatalf("%s missing %v", level, want)
		}
	}
}

// +case=Only an instantiated namespace supplies a runtime type query.
func TestTSCallExportMeanings(t *testing.T) {
	const model = `export namespace Types {export interface Row{}}
export namespace Values {export const row=1}`
	const src = `import {Types,Values} from "../lib/model"
export type Check = [typeof Types, typeof Values]`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		docs := []cg.Document{
			{Path: "app/use.ts", Content: []byte(src)},
			{Path: "lib/model.ts", Content: []byte(model)},
		}
		g, _, err := cg.Analyze(t.Context(), "exports", docs, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, r := range g.Relations() {
			if r.Location.Path != "app/use.ts" || r.Kind != cg.UsesType && r.Kind != cg.Reads && r.Kind != cg.Uses {
				continue
			}
			n, _ := g.Node(r.Target)
			if n.Name != "Values" || n.Kind != cg.Namespace || r.Kind != cg.UsesType || r.Confidence != cg.Exact {
				t.Fatalf("%s unexpected query %+v to %+v", level, r, n)
			}
			checkDependencyEvidence(t, g, r.ID)
			count++
		}
		if count != 1 {
			t.Fatalf("%s got %d queries", level, count)
		}
	}
}

// +case=Only the SDK-proven literal access can select the instance method.
// An explicit this parameter overrides lexical this even inside an arrow.
func TestTSCallReceiverBoundaries(t *testing.T) {
	const src = `class Box {
  save() {}
  call(this: unknown) { this.save(); return () => this.save() }
}
function run(b: Box, k: string) { Box.save(); b[k](); b["save"]() }`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, _, err := cg.Analyze(t.Context(), "receiver", []cg.Document{{Path: "box.ts", Content: []byte(src)}}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		for _, r := range g.Relations() {
			if r.Kind != cg.Calls {
				continue
			}
			target, _ := g.Node(r.Target)
			if target.QualifiedName != "Box.save" || src[r.Location.StartByte:r.Location.EndByte] != `b["save"]()` || r.Confidence != cg.Constrained {
				t.Fatalf("%s unexpected call %+v to %s", level, r, target.QualifiedName)
			}
			calls++
		}
		if calls != 1 {
			t.Fatalf("%s got %d calls", level, calls)
		}
	}
}
