package semantics_test

import (
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Library returns feed the next lookup while the argument and element keep their repository identities.
// +link=component://docs/compiler/README.md#语义环境
func TestSemanticEnvironment(t *testing.T) {
	const model = `export class Row { save() {} }
export function make(): Row { return new Row() }`
	const use = `import { make, Row } from "../lib/model"
export function run(rows: Row[], dict: Record<string, Row>, text: string, map: Map<string, Row>, err: Error) {
    rows.push(make()).toFixed()
    rows.join(",").toLowerCase()
    rows.length.toFixed();
    (rows.length * 100 / 3).toFixed(2).trim()
    const parts = ["x", "y"] as const
    parts.join(",").trim()
    const empty = []
    empty.push(text)
    empty.join().trim()
    map.size.toFixed()
    map.has(text)
    text.split(",")[0].toUpperCase()
    new Date().toISOString().trim();
    new DataView(new ArrayBuffer(4)).getUint8(0).toFixed();
    new Uint16Array(8).subarray(2).byteLength.toFixed();
    /abc/.test(err.message)
    dict[text].save()
    rows.map(row => row.save())
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, path := range []string{"app/use.ts", "app/use.tsx"} {
			g, report, err := cg.Analyze(t.Context(), "environment", []cg.Document{
				{Path: "lib/model.ts", Content: []byte(model)},
				{Path: path, Content: []byte(use)},
			}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range report.Gaps() {
				t.Errorf("%s %s unexpected diagnostic %+v", level, path, d)
			}
			var calls []string
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls || edge.Location.Path != path {
					continue
				}
				target, _ := g.Node(edge.Target)
				calls = append(calls, target.QualifiedName)
				checkDependencyEvidence(t, g, edge.ID)
			}
			slices.Sort(calls)
			if !slices.Equal(calls, []string{"Row.save", "Row.save", "make"}) {
				t.Errorf("%s %s calls %v", level, path, calls)
			}
			if level == analysis.O2 {
				count := 0
				for _, group := range report.Analysis.Resolutions {
					if group.Origin == pkg.OriginBuiltin && group.Status == pkg.StatusResolved {
						count += group.Count
						if group.CrossDocument != 0 {
							t.Fatal(group)
						}
					}
				}
				if count < 14 {
					t.Errorf("missing builtin uses: %+v", report.Analysis.Resolutions)
				}
			}
		}
	}
}

// +case=An array operation with a fixed result needs no element proof.
// A method named map alone does not establish an array result.
// +link=component://docs/compiler/analysis.md#数组元素类型
func TestArrayShape(t *testing.T) {
	const model = `export class Row { save() {} }
export class Custom { join(): Row { return new Row() } }
export class Factory { map(): Custom { return new Custom() } }`
	const head = `import { Row, Factory } from '../model/items'
export function run(rows: Row[], dict: Record<string,Row>, factory:Factory) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"map", "dict[rows.map(x=>missing(x)).join()].save()", row},
		{"array", "dict[[missing,rows].join()].save()", row},
		{"tuple", "const pair=[missing,rows] as const; dict[pair.join()].save()", row},
		{"array element", "[missing, rows[0]][0].save()", nil},
		{"spread", "rows[[...missing].length].save()", row},
		{"element unknown", "rows.map(x=>missing(x))[0].save()", nil},
		{"opaque annotation", "const ys: any[] = []; dict[ys.join()].save()", row},
		{"opaque object", "const ys: ReadonlyArray<object> = []; rows[ys.length].save()", row},
		{"unresolved annotation", "const ys: Missing[] = []; dict[ys.join()].save()", nil},
		{"unresolved element", "const ys: Missing[] = [rows[0]]; ys[0].save()", nil},
		{"opaque element", "const ys: any[] = [rows[0]]; ys[0].save()", nil},
		{"opaque scalar", "const ys: any = []; dict[ys.join()].save()", nil},
		{"alias", "const ys = rows.map(x=>missing(x)); dict[ys.join()].save()", row},
		{"callback index", "const ys = [missing]; ys.forEach((x,i)=>rows[i].save())", row},
		{"callback element", "const ys = [missing,rows[0]]; ys.forEach(x=>x.save())", nil},
		{"independent mapper", "[missing].map(()=>rows[0])[0].save()", row},
		{"chained", "const ys = [missing].filter(x=>x); dict[ys.join()].save()", row},
		{"full element", "const ys = rows.map(x=>x); ys.forEach(x=>x.save())", row},
		{"mixed receiver", "const ys = rows.length ? [missing] : factory.map(); dict[ys.join()].save()", nil},
		{"overwritten", "let ys = [missing]; ys = factory.map(); ys.join().save()", row},
		{"unknown result", "const ys = missing.map(); dict[ys.join()].save()", nil},
		{"unknown receiver", "dict[missing.map().join()].save()", nil},
		{"repository method", "factory.map().join().save()", row},
		{"repository result", "dict[factory.map().join()].save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, "", head+tc.use+"\n}", tc.want) })
	}
}

// +case=Explicit runtime globals survive regeneration of the ES declaration inventory.
func TestEnvironmentRuntimeNames(t *testing.T) {
	for _, path := range []string{"app.js", "app.ts"} {
		_, report, err := cg.Analyze(t.Context(), "runtime", []cg.Document{
			{Path: path, Content: []byte(`function run(input) { WebAssembly.compile(input); Iterator.from(input) }`)},
		}, cg.Options{Level: analysis.O2})
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Gaps()) != 0 {
			t.Fatalf("%s: %+v", path, report.Gaps())
		}
	}
}

// +case=The same spelling is insufficient evidence for a library member or value.
func TestSemanticEnvironmentShadowing(t *testing.T) {
	docs := []cg.Document{
		{Path: "lib/types.ts", Content: []byte(`export class Date { toISOString() {} }
export class Record { push() {} length = 1 }
export interface Partial { id: number }`)},
		{Path: "app/main.ts", Content: []byte(`import { Date, Record } from "../lib/types"
import type * as domain from "../lib/types"
export function run(row: Record, opts: domain.Partial) { new Date().toISOString(); row.push(); return row.length }`)},
		{Path: "app/unknown.ts", Content: []byte(`export function use(x: unknown) { Record(); x.push(); return x.length }`)},
	}
	g, report, err := cg.Analyze(t.Context(), "shadow", docs, cg.Options{Level: analysis.O2})
	if err != nil {
		t.Fatal(err)
	}
	var targets, gaps []string
	for _, edge := range g.Relations() {
		if edge.Location.Path != "app/main.ts" {
			continue
		}
		if edge.Kind != cg.Calls && edge.Kind != cg.Reads && edge.Kind != cg.UsesType {
			continue
		}
		n, _ := g.Node(edge.Target)
		if n.Location != nil && n.Location.Path == "lib/types.ts" && (edge.Kind != cg.UsesType || n.Name == "Partial") {
			targets = append(targets, n.QualifiedName)
			checkDependencyEvidence(t, g, edge.ID)
		}
	}
	for _, d := range report.Gaps() {
		if d.Location.Path != "app/unknown.ts" {
			t.Errorf("unexpected gap %+v", d)
		}
		gaps = append(gaps, d.Message)
	}
	slices.Sort(targets)
	slices.Sort(gaps)
	if !slices.Equal(targets, []string{"Date", "Date.toISOString", "Partial", "Record.length", "Record.push"}) || !slices.Equal(gaps, []string{"Record", "length", "push"}) {
		t.Fatalf("targets %v, gaps %v", targets, gaps)
	}
}

// +case=External receiver types follow aliases, array elements and declared results across documents.
func TestExternalEnvironment(t *testing.T) {
	docs := []cg.Document{
		{Path: "package.json", Content: []byte(`{"name":"app"}`)},
		{Path: "lib/model.ts", Content: []byte(`import {Client} from "sdk"
export type Handle = Client
export function open(): Handle { return new Client() }
export function payload() { return 1 }`)},
		{Path: "app/use.ts", Content: []byte(`import {Handle, open, payload} from "../lib/model"
import * as lib from "sdk"
import {Client} from "sdk"
export function run(x: Handle, list: lib.Client[], direct: import("sdk").Client, either: Client | lib.Other) {
    const copy = x
    copy.send(payload())
    list[0].close()
    direct.start()
    either.run()
    const other = new Client()
    other.stop()
    return open().status
}`)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, report, err := cg.Analyze(t.Context(), "external", docs, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range report.Gaps() {
			t.Errorf("%s unexpected diagnostic %+v", level, d)
		}
		var calls []string
		for _, edge := range g.Relations() {
			if edge.Kind == cg.Calls {
				target, _ := g.Node(edge.Target)
				calls = append(calls, target.QualifiedName)
				checkDependencyEvidence(t, g, edge.ID)
			}
		}
		slices.Sort(calls)
		if !slices.Equal(calls, []string{"open", "payload"}) {
			t.Errorf("%s calls %v", level, calls)
		}
		if level == analysis.O2 {
			count := 0
			for _, group := range report.Analysis.Resolutions {
				if group.Origin == pkg.OriginExternal && group.Status == pkg.StatusResolved {
					count += group.Count
				}
			}
			if count < 12 {
				t.Errorf("external uses %d: %+v", count, report.Analysis.Resolutions)
			}
		}
	}
}

// +case=An imported spelling, an unknown result or a single union branch cannot classify the next receiver.
func TestExternalEnvironmentBoundaries(t *testing.T) {
	docs := []cg.Document{
		{Path: "app/package.json", Content: []byte(`{"name":"app"}`)},
		{Path: "app/use.ts", Content: []byte(`import {Client} from "sdk"
class Local { work() {} }
export function run(c: Client, mixed: Client | Local, xs: Client[]) {
    c.send().untyped()
    mixed.ambiguous()
    xs.notAnArrayMethod()
}
export function shadow<Client>(c: Client) { c.missing() }
export function erase(c: Client, other: unknown, u: any) {
    c = other
    c.replaced()
    const copy: unknown = c
    copy.opaque()
    u.unchecked()
}`)},
		{Path: "outside/use.ts", Content: []byte(`import {Client} from "sdk"
export function run(c: Client) { c.unclassified() }`)},
	}
	_, report, err := cg.Analyze(t.Context(), "boundaries", docs, cg.Options{Level: analysis.O2})
	if err != nil {
		t.Fatal(err)
	}
	var gaps []string
	for _, d := range report.Gaps() {
		if d.Code == "dynamic_call" || d.Code == "unresolved_call" {
			gaps = append(gaps, d.Message)
		}
	}
	slices.Sort(gaps)
	if !slices.Equal(gaps, []string{"ambiguous", "missing", "notAnArrayMethod", "opaque", "replaced", "unchecked", "unclassified", "untyped"}) {
		t.Errorf("gaps %v: %+v", gaps, report.Gaps())
	}
}

// +case=Rebinding cached source facts to a repository SDK restores all three dependency levels.
func TestExternalEnvironmentRebind(t *testing.T) {
	ctx := t.Context()
	doc := cg.Document{Path: "app/main.ts", Content: []byte(`import {Client} from "sdk"
export function run(c: Client) { c.send() }`)}
	b, report, err := buildTestBuilder(ctx, "rebind", []cg.Document{
		doc, {Path: "app/package.json", Content: []byte(`{"name":"app"}`)},
		{Path: "lib/client.ts", Content: []byte(`export class Client { send() {} }`)},
	}, cg.Options{Level: analysis.O2})
	if err != nil || len(report.Gaps()) != 0 {
		t.Fatal(err, report.Gaps())
	}
	facts, err := b.Extract(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	resolution := cg.ImportResolution{Document: doc.Path, Import: facts.Imports[0], Confidence: cg.Exact, Basis: "workspace_manifest"}
	if err := b.SetInputs(nil, []cg.ImportResolution{resolution}); err != nil {
		t.Fatal(err)
	}
	_, report, err = b.Analyze(ctx)
	if err != nil || !hasDiagnostic(report, "dynamic_call") {
		t.Fatal(err, report.Gaps())
	}
	resolution.Targets = []string{"lib/client.ts"}
	if err := b.SetInputs(nil, []cg.ImportResolution{resolution}); err != nil {
		t.Fatal(err)
	}
	g, report, err := b.Analyze(ctx)
	if err != nil || len(report.Gaps()) != 0 {
		t.Fatal(err, report.Gaps())
	}
	for _, edge := range g.Relations() {
		if edge.Kind == cg.Calls {
			target, _ := g.Node(edge.Target)
			if target.QualifiedName != "Client.send" {
				t.Fatal(target)
			}
			checkDependencyEvidence(t, g, edge.ID)
			return
		}
	}
	t.Fatal("missing rebound call")
}

// +case=An exact bare-package mapping belongs only to its importer.
// +link=component://docs/frontend/typescript.md#外部接收者
func TestExternalEnvironmentScopedMapping(t *testing.T) {
	const src = "import {Client} from 'sdk'\nexport function run(c: Client) { c.send() }"
	doc := cg.Document{Path: "app/use.ts", Content: []byte(src)}
	b, _, err := buildTestBuilder(t.Context(), "scoped", []cg.Document{
		doc, {Path: "app/other.ts", Content: []byte(src)},
		{Path: "package.json", Content: []byte(`{"name":"app"}`)},
		{Path: "lib/client.ts", Content: []byte("export class Client { send() {} }")},
	}, cg.Options{Level: analysis.O2})
	if err != nil {
		t.Fatal(err)
	}
	facts, err := b.Extract(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetInputs(nil, []cg.ImportResolution{{
		Document: doc.Path, Import: facts.Imports[0], Targets: []string{"lib/client.ts"}, Confidence: cg.Exact, Basis: "fixture",
	}}); err != nil {
		t.Fatal(err)
	}
	g, report, err := b.Analyze(t.Context())
	if err != nil || len(report.Gaps()) != 0 {
		t.Fatal(err, report.Gaps())
	}
	target := g.Find("lib/client.ts", cg.Method, "Client.send")[0]
	calls := g.RelationsTo(target.ID, cg.Calls)
	if len(calls) != 1 || calls[0].Location.Path != doc.Path {
		t.Fatal(calls)
	}
	checkDependencyEvidence(t, g, calls[0].ID)
}

// +case=An inline import type and a named import can share a package.
// A dependent file must retain both property targets when the two mappings agree.
// +link=component://docs/frontend/typescript.md#编译器提供的接收者类型
func TestInlineTypeImportResolution(t *testing.T) {
	ctx := t.Context()
	model := cg.Document{Path: "model/job.ts", Content: []byte(`import type { Result } from "sdk"
export interface Job { result: Result; input: import("sdk").Input }`)}
	b, _, err := buildTestBuilder(ctx, "inline", []cg.Document{
		model,
		{Path: "sdk/types.ts", Content: []byte(`export interface Result { label: string }
export interface Input { size: number }`)},
		{Path: "app/read.ts", Content: []byte(`import type { Job } from "../model/job"
export function read(job: Job) { return [job.result.label, job.input.size] }`)},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	facts, err := b.Extract(ctx, model)
	if err != nil || len(facts.Imports) != 2 {
		t.Fatal(err, facts.Imports)
	}
	var rc []cg.ImportResolution
	for _, imp := range facts.Imports {
		rc = append(rc, cg.ImportResolution{
			Document: model.Path, Import: imp, Targets: []string{"sdk/types.ts"}, Confidence: cg.Exact, Basis: "fixture",
		})
	}
	for _, mapped := range []bool{true, false} {
		if !mapped {
			// An explicit miss for the second use must invalidate the earlier proof.
			rc[1].Targets = nil
		}
		if err := b.SetInputs(nil, rc); err != nil {
			t.Fatal(err)
		}
		g, _, err := b.Analyze(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"Result.label", "Input.size"} {
			target := g.Find("sdk/types.ts", cg.Property, name)
			if len(target) != 1 {
				t.Fatalf("%s: %v", name, target)
			}
			reads := g.RelationsTo(target[0].ID, cg.Reads)
			if !mapped {
				if len(reads) != 0 {
					t.Errorf("%s: conflicting mapping retained %v", name, reads)
				}
				continue
			}
			if len(reads) != 1 || reads[0].Location.Path != "app/read.ts" {
				t.Errorf("%s: got reads %v", name, reads)
				continue
			}
			checkDependencyEvidence(t, g, reads[0].ID)
		}
	}
}

// +case=A repository extension of an opaque type still owns its declared fields.
// +link=component://docs/compiler/README.md#语义环境
func TestExternalEnvironmentIntersection(t *testing.T) {
	docs := []cg.Document{
		{Path: "package.json", Content: []byte(`{"name":"app"}`)},
		{Path: "lib/model.ts", Content: []byte(`import type {Options} from "sdk"
export interface Job { config: Options & { label: string } }`)},
		{Path: "app/use.ts", Content: []byte(`import type {Job} from "../lib/model"
export function run(job: Job) { return job.config.label.trim() }`)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, report, err := cg.Analyze(t.Context(), "extension", docs, cg.Options{Level: level})
		if err != nil || len(report.Gaps()) != 0 {
			t.Fatal(level, err, report.Gaps())
		}
		var reads []string
		for _, edge := range g.Relations() {
			if edge.Kind != cg.Reads || edge.Location.Path != "app/use.ts" {
				continue
			}
			target, _ := g.Node(edge.Target)
			reads = append(reads, target.QualifiedName)
			checkDependencyEvidence(t, g, edge.ID)
		}
		slices.Sort(reads)
		if !slices.Equal(reads, []string{"Job.config", "Job.config.label"}) {
			t.Errorf("%s reads %v", level, reads)
		}
	}
}

// +case=Only a proven branch supplies a builtin receiver. A later write or an alternative path loses that evidence.
// +link=component://docs/compiler/analysis.md#控制流与类型收窄
func TestEnvironmentInstanceGuards(t *testing.T) {
	const src = `export function guarded(x: unknown) {
    if (x instanceof Date) return x.toISOString()
    if (x instanceof RegExp) return x.test("")
    return x instanceof Error ? x.message.trim() : ""
}
export function caught() {
    try { throw 0 } catch (e) { return e instanceof Error ? e.message : "" }
}
export function check(x: unknown, y: unknown) {
    if (!(x instanceof Error)) return x.message.trim()
    if (y instanceof Error) { y = 1; return y.name.trim() }
    return y.message.trim()
}`
	augmented := &cg.TypeScriptLibrary{
		Files: map[string]string{"runtime.d.ts": "interface Error { context?: string } interface Date { zone?: string }"},
		Roots: []string{"runtime.d.ts"},
	}
	for _, project := range []*cg.TypeScriptLibrary{nil, augmented} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			_, report, err := cg.Analyze(t.Context(), "guards", []cg.Document{{Path: "app.ts", Content: []byte(src)}}, cg.Options{
				Level: level, Components: []cg.Component{{Root: ".", TypeScriptLibrary: project}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var lines []int
			for _, d := range report.Gaps() {
				if d.Code == "dynamic_call" || d.Code == "unresolved_call" {
					lines = append(lines, d.Location.Line)
				} else if d.Location.Line < 10 {
					t.Errorf("unexpected diagnostic %+v", d)
				}
			}
			slices.Sort(lines)
			if !slices.Equal(lines, []int{10, 11, 12}) {
				t.Fatalf("%s gaps %+v", level, report.Gaps())
			}
		}
	}
}

// +case=Local constructors and repository subclasses retain their declared members.
func TestEnvironmentInstanceOwners(t *testing.T) {
	const model = `export class Row extends Error { save() {} }
export class Other { save() {} }`
	const api = `export {Other as Error} from "../model/items"`
	checkModelCalls(t, model, api, `import {Error} from "../api/list"
export function run(x:unknown){if (x instanceof Error) x.save()}`, []string{"Other.save"})
	checkModelCalls(t, model, api, `import {Row} from "../model/items"
export function run(x:Row){if (x instanceof Error) x.save()}`, []string{"Row.save"})
}

// +case=A matching key explains the lookup, not the value's callability or
// the existence of a named field. Preserve navigation after the lookup.
// +link=component://docs/compiler/analysis.md#索引签名
func TestTypeScriptIndexReadResolution(t *testing.T) {
	const use = `import { Row } from "./row"
export function run(dict: Record<string, Row>, keys: Record<"one"|"two", Row>,
  data: Record<string, unknown>, open: { [key: string]: Row },
  mixed: Record<string, Row> | { other: Row }, nums: Record<number, Row>) {
  dict.first.save()
  keys.one.save()
  open.last.save()
  const x = data.input
  keys.missing
  nums.invalid
  mixed.absent
  data.invoke()
  data.input.value
  data.changed = 1
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, report, err := cg.Analyze(t.Context(), "index-reads", []cg.Document{
			{Path: "row.ts", Content: []byte("export class Row { save() {} }")},
			{Path: "use.ts", Content: []byte(use)},
		}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		var calls int
		for _, edge := range g.Relations() {
			if edge.Kind == cg.Calls && edge.Location.Path == "use.ts" {
				target, _ := g.Node(edge.Target)
				if target.QualifiedName != "Row.save" {
					t.Fatalf("unexpected target: %+v", target)
				}
				calls++
			}
		}
		if calls != 3 {
			t.Fatalf("%s: got %d calls, diagnostics: %+v", level, calls, report.Gaps())
		}
		if level == analysis.O2 {
			var builtin int
			for _, group := range report.Analysis.Resolutions {
				if group.Origin == pkg.OriginBuiltin && group.Status == pkg.StatusResolved {
					builtin += group.Count
				}
			}
			if builtin < 5 {
				t.Errorf("missing index read proofs: %+v", report.Analysis.Resolutions)
			}
			var gaps []string
			for _, d := range report.Gaps() {
				gaps = append(gaps, d.Message)
			}
			slices.Sort(gaps)
			if !slices.Equal(gaps, []string{"absent", "changed", "index_signature", "invalid", "invoke", "missing", "value"}) {
				t.Errorf("unexpected gaps: %+v", report.Gaps())
			}
		}
	}
}

// +case=Decoded keys alone cannot dispatch. A later write or a checked
// key can independently establish a repository target.
// +link=component://docs/compiler/analysis.md#索引签名
func TestDecodedDataReads(t *testing.T) {
	const use = `import {Row} from "../model/row"
export function use(raw:string, row:Row, key:string, rows:Record<string,Row>) {
  const data = JSON.parse(raw)
  const copy = data
  const deep = copy[key][0].name
  copy.id
  copy.action()
  copy.entry = row
  data.entry.save()
  if (typeof data.key === "string") rows[data.key].save()
  rows[data.key].save()
  if (Array.isArray(copy)) copy.map(x => x.label)
  JSON.parse(raw).direct()
  JSON.parse(raw).nested.key
  JSON.parse(raw, (k,v) => row).unproven
  const parsed:Row = JSON.parse(raw)
  parsed.save()
  const checked:unknown = data.key
  if (typeof checked === "string") rows[checked].save()
}`

	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, file := range []string{"src/main.ts", "src/main.tsx"} {
			g, report, err := cg.Analyze(t.Context(), "data", []cg.Document{
				{Path: "model/row.ts", Content: []byte("export class Row { save() {} }")},
				{Path: file, Content: []byte(use)},
			}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			var calls []int
			for _, edge := range g.Relations() {
				if edge.Kind != cg.Calls {
					continue
				}
				target, _ := g.Node(edge.Target)
				if target.QualifiedName != "Row.save" || target.Location == nil || target.Location.Path != "model/row.ts" || edge.Location.Path != file {
					t.Fatalf("%s %s: unexpected call %+v to %+v", level, file, edge, target)
				}
				calls = append(calls, edge.Location.Line)
				checkDependencyEvidence(t, g, edge.ID)
			}
			slices.Sort(calls)
			// Both reads of rows[data.key] have an any key, including the
			// guarded access. The checked local on line 19 narrows to string.
			if !slices.Equal(calls, []int{9, 17, 19}) {
				t.Errorf("%s %s: Row.save at %v", level, file, calls)
			}
			want := []decodedGap{
				{7, 3, cg.Calls, "action", cg.DiagnosticDynamic}, {8, 8, cg.Writes, "entry", cg.DiagnosticDynamic},
				{10, 37, cg.Calls, "save", cg.DiagnosticUnknown}, {11, 3, cg.Calls, "save", cg.DiagnosticUnknown}, {13, 3, cg.Calls, "direct", cg.DiagnosticDynamic},
			}
			if level == analysis.O2 {
				want = append(want, []decodedGap{
					{5, 29, cg.Reads, "name", cg.DiagnosticDynamic}, {6, 8, cg.Reads, "id", cg.DiagnosticDynamic}, {9, 8, cg.Reads, "entry", cg.DiagnosticDynamic},
					{10, 19, cg.Reads, "key", cg.DiagnosticDynamic}, {10, 47, cg.Reads, "key", cg.DiagnosticDynamic}, {11, 13, cg.Reads, "key", cg.DiagnosticDynamic},
					{12, 44, cg.Reads, "label", cg.DiagnosticUnknown}, {14, 19, cg.Reads, "nested", cg.DiagnosticDynamic}, {14, 26, cg.Reads, "key", cg.DiagnosticDynamic},
					{15, 33, cg.Reads, "unproven", cg.DiagnosticDynamic}, {18, 32, cg.Reads, "key", cg.DiagnosticDynamic},
				}...)
			}
			checkDecodedGaps(t, file, report.Gaps(), want)
		}
	}
}

// +case=The builtin call has no result member proof. A shadowed JSON
// parameter needs a real declaration to resolve either parse or its result.
// +link=component://docs/compiler/analysis.md#索引签名
func TestDecodedDataRequiresStandardCall(t *testing.T) {
	const src = `export function read(raw:string) {
  const a = JSON.parse(raw, (_, x) => x)
  const b = JSON.parse(...[raw])
  const c = JSON.parse<unknown>(raw)
  const d = JSON.parse()
  const data=JSON.parse(raw) as any
  data.nested.field
  data.action()
  const opaque=JSON.parse(raw) as unknown
  opaque.hidden
  const other=JSON.parse(raw, (_, x) => x) as any
  other.revived
  a.unsafe
  b.spread
  c.explicit
  d.empty
}
export function replaced(raw:string, JSON:any) {
  const result = JSON.parse(raw)
  return result.fake
}
import {Decoder} from "../model/decoder"
export function custom(raw:string, JSON:Decoder) {
  return JSON.parse(raw).fake
}`

	const model = "export class Item {fake:string = ''}; export class Decoder {parse(raw:string):Item {throw 0}}"
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, file := range []string{"src/use.ts", "src/use.tsx"} {
			g, report, err := cg.Analyze(t.Context(), "data", []cg.Document{
				{Path: file, Content: []byte(src)},
				{Path: "model/decoder.ts", Content: []byte(model)},
			}, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			var calls, reads int
			for _, edge := range g.Relations() {
				target, _ := g.Node(edge.Target)
				if edge.Kind == cg.Calls {
					if target.QualifiedName != "Decoder.parse" || edge.Location.Line != 24 {
						t.Fatalf("unexpected call %+v to %+v", edge, target)
					}
					calls++
				} else if edge.Kind == cg.Reads && target.QualifiedName == "Item.fake" {
					if edge.Location.Line != 24 {
						t.Fatalf("unexpected read %+v", edge)
					}
					reads++
				} else {
					continue
				}
				if edge.Location.Path != file || target.Location == nil || target.Location.Path != "model/decoder.ts" {
					t.Fatalf("wrong decoder source: %+v to %+v", edge, target)
				}
				checkDependencyEvidence(t, g, edge.ID)
			}
			if calls != 1 || reads != 1 {
				t.Errorf("%s %s: typed parse calls %d, fake reads %d", level, file, calls, reads)
			}
			// Item.fake in another document keeps the read in the O1 plan.
			// It cannot resolve the untyped shadow on line 20.
			want := []decodedGap{{8, 3, cg.Calls, "action", cg.DiagnosticDynamic}, {19, 18, cg.Calls, "parse", cg.DiagnosticDynamic}, {20, 17, cg.Reads, "fake", cg.DiagnosticUnknown}}
			if level == analysis.O2 {
				want = append(want, []decodedGap{
					{7, 8, cg.Reads, "nested", cg.DiagnosticDynamic}, {7, 15, cg.Reads, "field", cg.DiagnosticDynamic}, {10, 10, cg.Reads, "hidden", cg.DiagnosticUnknown},
					{12, 9, cg.Reads, "revived", cg.DiagnosticDynamic}, {13, 5, cg.Reads, "unsafe", cg.DiagnosticDynamic}, {14, 5, cg.Reads, "spread", cg.DiagnosticUnknown},
					{15, 5, cg.Reads, "explicit", cg.DiagnosticUnknown}, {16, 5, cg.Reads, "empty", cg.DiagnosticUnknown},
				}...)
			}
			checkDecodedGaps(t, file, report.Gaps(), want)
		}
	}
}

type decodedGap struct {
	line, column int
	kind         cg.RelationKind
	name         string
	category     cg.DiagnosticCategory
}

func checkDecodedGaps(t *testing.T, file string, got []cg.Diagnostic, want []decodedGap) {
	t.Helper()
	for _, d := range got {
		code, status, reason := "unresolved_reference", pkg.StatusUnresolved, "receiver_type_unknown"
		if d.Category() == cg.DiagnosticDynamic {
			code, status, reason = "dynamic_reference", pkg.StatusDynamic, "dynamic_receiver"
		}
		if d.Relation == cg.Calls {
			code, status = "dynamic_call", pkg.StatusDynamic
		}
		gap := decodedGap{d.Location.Line, d.Location.Column, d.Relation, d.Message, d.Category()}
		i := slices.Index(want, gap)
		if i < 0 || d.Location.Path != file || d.Origin != pkg.OriginUnknown || d.Status != status || d.Code != code || d.Reason != reason {
			t.Errorf("unexpected diagnostic: %+v", d)
			continue
		}
		want = slices.Delete(want, i, i+1)
	}
	if len(want) > 0 {
		t.Errorf("%s missing diagnostics: %+v", file, want)
	}
}

// +case=Projected fields use their type document's imports, including a
// generic argument supplied from a third document. Local gaps stay visible.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoProjectedReceiverOrigins(t *testing.T) {
	docs := []cg.Document{
		{Path: "app/use.go", Content: []byte(`package app
import ("example.org/box"; svc "example.org/local"; "example.org/factory")
func Run(c box.Client, b box.Box[svc.Item], in <-chan box.Client) {
 c.Remote.Send()
 _ = c.Remote.Name
 c.List[0].Send()
 factory.Make().Item.Send()
 b.Item.Save()
 b.Item.Missing()
 c.Unknown.Send()
 (<-in).Open().Send()
 x := <-in
 load := x.Open
 _ = load().Name
 _, remote := x.Pair()
 remote.Send()
 cursor := c.Remote
 cursor = cursor.Next()
 cursor.Send()
 fromVariable := client.Open
 fromVariable().Send()
 fromParens := (client).Open
 fromParens().Send()
 fromPackage := factory.Open
 fromPackage().Send()
 func(){
  c.Remote.Send()
 }()
}`)},
		{Path: "app/client.go", Content: []byte(`package app; import "example.org/box"; var client box.Client`)},
		{Path: "box/client.go", Content: []byte(`package box
import svc "vendor.example/sdk"
type Client struct{Remote svc.Item; List []svc.Item; Unknown Missing}
func (Client) Open() svc.Item { panic(0) }
func (Client) Pair() (int, svc.Item) { panic(0) }
type Box[T any] struct{Item T}`)},
		{Path: "factory/make.go", Content: []byte(`package factory
import ("example.org/box"; svc "vendor.example/sdk")
func Open() svc.Item {panic(0)}
func Make() box.Box[svc.Item]{panic(0)}`)},
		{Path: "local/item.go", Content: []byte("package local; type Item struct{}; func(Item) Save(){}")},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, r, err := cg.Analyze(t.Context(), "origins", docs, cg.Options{Level: level, ModulePath: "example.org", Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		var gaps []int
		for _, d := range r.Gaps() {
			if d.Location.Path == "app/use.go" {
				gaps = append(gaps, d.Location.Line)
			}
		}
		slices.Sort(gaps)
		if !slices.Equal(gaps, []int{9, 10}) {
			t.Errorf("%s gaps %v: %+v", level, gaps, r.Gaps())
		}
		// Each call and field access keeps a resolved external use.
		external := 0
		for _, group := range r.Analysis.Resolutions {
			if group.Origin == pkg.OriginExternal && group.Status == pkg.StatusResolved {
				external += group.Count
			}
		}
		if level == analysis.O2 && external < 13 {
			t.Errorf("external uses: %+v", r.Analysis.Resolutions)
		}
		var local, reads, opens, pairs int
		for _, edge := range g.Relations() {
			n, _ := g.Node(edge.Target)
			if edge.Kind == cg.Calls && n.QualifiedName == "Item.Save" && n.Location.Path == "local/item.go" {
				local++
			}
			if edge.Kind == cg.Calls && n.QualifiedName == "Client.Open" {
				opens++
			}
			if edge.Kind == cg.Calls && n.QualifiedName == "Client.Pair" {
				pairs++
			}
			if edge.Kind == cg.Reads && n.QualifiedName == "Client.Remote" {
				reads++
			}
		}
		if local != 1 || reads != 4 || opens != 4 || pairs != 1 {
			t.Errorf("%s local calls %d, field reads %d, Open %d, Pair %d", level, local, reads, opens, pairs)
		}
	}
}

// +case=A proven standard result can supply a repository index without creating a library target.
// +link=component://docs/frontend/typescript.md#标准库类型模型
func TestStandardInstanceChains(t *testing.T) {
	const model = `export class Row { save() {} }`
	const head = `import {Row} from '../model/items'
export function run(rows: Row[], dict: Record<string, Row>, view: DataView, x: unknown) {
`
	row := []string{"Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"construction", "const a = new Uint8Array(8); rows[a.subarray(2).slice().byteLength].save()", row},
		{"annotation", "rows[view.buffer.slice(0).byteLength].save()", row},
		{"typed array buffer", "const bytes = new Uint8Array(8); rows[bytes.buffer.slice(0).byteLength].save()", row},
		{"guard", "if (x instanceof Float32Array) rows[x.reverse().length].save()", row},
		{"inherited", "dict[new TypeError().message.trim()].save()", row},
		{"unknown", "rows[x.subarray(0).byteLength].save()", nil},
		{"overload", "rows[new Uint8Array(8).reduce((a,b)=>a+b)].save()", row},
		{"spread index", "rows[Math.max(...[1,2])].save()", row},
		{"wrong callback result", "rows[new Uint8Array(8).reduce((a,b)=>'x')].save()", nil},
		{"shadowed type", "type Uint8Array = unknown; const a: Uint8Array = x; rows[a.byteLength].save()", nil},
		{"type-only shadow", "type Uint8Array = unknown; rows[new Uint8Array(8).byteLength].save()", row},
		{"shadowed value", "const Uint8Array = x; rows[new Uint8Array(8).byteLength].save()", nil},
		{"shadowed guard", "const Float32Array = view; if (x instanceof Float32Array) rows[x.length].save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, "", head+tc.use+"\n}", tc.want) })
	}
	checkModelCalls(t, model, "", `import {Row} from '../model/items'
export function run<DataView>(rows:Row[], view:DataView) { rows[view.byteLength].save() }`, nil)
}
