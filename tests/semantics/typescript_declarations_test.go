package semantics_test

import (
	"reflect"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Use the defining module for declared and inferred types, even if
// the caller shadows the type name or reaches it through another module.
// +link=component://docs/compiler/analysis.md#声明类型
func TestImportedValueTypes(t *testing.T) {
	const model = `export interface Service { label: string; run(): void }
export class Client { count = 0; save() {} }
export interface Container<T> { current: T }`
	const api = `import { Service, Client, Container } from "./model"
export const service: Service = { label: "", run() {} }
const initial = new Client()
export const copy = initial
function create() { return new Client() }
export const built = create()
export const box: Container<Client> = { current: initial }
export const remote: Container<Service> = { current: service }
export const factory = create
export default initial`
	const barrel = `export { service as endpoint, default } from "./api"
export * from "./api"`
	for _, tc := range []struct {
		name, imports, body string
		want                []string
	}{
		{"annotation", `import { service } from "./api"`, "service.run(); service.label; service.label = 'ok'", []string{"calls Service.run", "reads Service.label", "writes Service.label"}},
		{"renamed", `import { endpoint as svc } from "./barrel"`, "svc.run()", []string{"calls Service.run"}},
		{"namespace", `import * as api from "./barrel"`, "api.endpoint.run(); api.copy.save()", []string{"calls Client.save", "calls Service.run"}},
		{"default", `import instance from "./barrel"`, "instance.save()", []string{"calls Client.save"}},
		{"initializer", `import { built } from "./barrel"`, "built.count; built.save()", []string{"calls Client.save", "reads Client.count"}},
		{"factory alias", `import { factory } from "./barrel"`, "factory().save()", []string{"calls Client.save"}},
		{"generic members", `import { box, remote } from "./api"`, "box.current.save(); remote.current.run()", []string{"calls Client.save", "calls Service.run", "reads Container.current", "reads Container.current"}},
		{"dynamic", "", `const { service: value } = await import("./api"); value.run()`, []string{"calls Service.run"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, ext := range []string{".ts", ".tsx"} {
				for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
					path := "use" + ext
					src := tc.imports + `
class Service {run() {}}
class Client {save() {}}
export async function use() { ` + tc.body + " }"
					g, report, err := cg.Analyze(t.Context(), "values", []cg.Document{
						{Path: "model.ts", Content: []byte(model)},
						{Path: "api.ts", Content: []byte(api)},
						{Path: "barrel.ts", Content: []byte(barrel)},
						{Path: path, Content: []byte(src)},
					}, cg.Options{Level: level})
					if err != nil {
						t.Fatal(err)
					}
					var got []string
					for _, r := range g.Relations() {
						if r.Location.Path != path || r.Kind != cg.Calls && r.Kind != cg.Reads && r.Kind != cg.Writes {
							continue
						}
						n, _ := g.Node(r.Target)
						if n.Location == nil {
							continue
						}
						if n.Location.Path == "model.ts" {
							got = append(got, string(r.Kind)+" "+n.QualifiedName)
						}
						if n.Location.Path == path && (n.Name == "save" || n.Name == "run") {
							t.Fatalf("shadow target: %+v", n)
						}
					}
					slices.Sort(got)
					if !slices.Equal(got, tc.want) {
						t.Fatalf("%s %s got %v want %v, diagnostics: %+v", level, path, got, tc.want, report.Gaps())
					}
				}
			}
		})
	}
}

// +case=Missing declarations, conflicting exports and unseeded cycles
// leave the receiver unknown. Explicit unsupported types block fallback.
func TestImportedValueBoundaries(t *testing.T) {
	const api = `import { Client } from "./model"
import { loop } from "./other"
export const opaque: unknown = new Client()
export let mutable = new Client()
export let typed: Client = new Client()
export const cycle = loop
export const shared = new Client()
export const client = new Client()`
	const use = `import { mutable, typed, opaque, cycle, client } from "./api"
import type { client as typeOnly } from "./api"
import { shared } from "./barrel"
function run(client: unknown) {
  client.save(); typeOnly.save(); opaque.save(); mutable.save()
  typed.save(); cycle.save(); shared.save()
}`
	g, _, err := cg.Analyze(t.Context(), "unknown", []cg.Document{
		{Path: "model.ts", Content: []byte(`export class Client { save() {} }`)},
		{Path: "api.ts", Content: []byte(api)},
		{Path: "other.ts", Content: []byte(`import { cycle } from "./api"; import { Client } from "./model"; export const loop = cycle; export const shared = new Client()`)},
		{Path: "barrel.ts", Content: []byte(`export * from "./api";export * from "./other"`)},
		{Path: "use.ts", Content: []byte(use)},
	}, cg.Options{Admission: cg.AnalysisAdmission()})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range g.Relations() {
		if r.Location.Path == "use.ts" && (r.Kind == cg.Calls || r.Kind == cg.BindsTo) {
			if n, _ := g.Node(r.Target); n.Name == "save" {
				t.Errorf("unexpected target at line %d: %s", r.Location.Line, n.QualifiedName)
			}
		}
	}
}

// +case=Rebind cached syntax when the type referenced by the exporter arrives.
func TestImportedValueRebuild(t *testing.T) {
	docs := []cg.Document{
		{Path: "use.ts", Content: []byte(`import { client } from "./api"; export function use(){client.save()}`)},
		{Path: "api.ts", Content: []byte(`import { Client } from "./model";export const client=new Client()`)},
		{Path: "model.ts", Content: []byte(`export class Client { save() {} }`)},
	}
	b, _, err := buildTestBuilder(t.Context(), "values", docs[:2], cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	before := b.Result()
	if _, err = addDocumentsSync(b, t.Context(), docs[2]); err != nil {
		t.Fatal(err)
	}
	full, _, err := cg.Analyze(t.Context(), "values", docs, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	q := `MATCH (:Function {name:'use'})-[:calls]->(:Method {name:'save'}) RETURN 1`
	if len(query(t, before, q, nil)) != 0 || len(query(t, b.Result(), q, nil)) != 1 || !reflect.DeepEqual(full.Relations(), b.Result().Relations()) {
		t.Fatal("declaration type did not track the current build")
	}
}
