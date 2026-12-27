package tsgo_test

import (
	"errors"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
)

// +case=The checker can prove external members while publishing only the local property read and call.
// +link=component://docs/languages.md#声明环境
func TestProjectAndRepositoryEvidence(t *testing.T) {
	const src = `import {expect} from "checks"
import {run} from "./model"
export function test() { expect(run().id).not.equal(1) }
export function unknown(expect:any) { expect(0).not.equal(2) }`
	const lib = `interface Match<T> { not: Match<T>; equal(value:T): void }
export declare function expect<T>(actual:T): Match<T>`
	for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
		project := tsgo.Project{Files: map[string]string{"checks/index.d.ts": lib}}
		opts := cg.Options{Level: level, Components: []cg.Component{{Root: ".", TypeScriptLibrary: &project,
			TypeScriptDeclarations: &cg.TypeScriptDeclarations{Modules: map[string]map[string]cg.DeclarationBinding{
				"checks": {"expect": {Value: "?", Call: "?"}},
			}}}}}
		b, err := cg.NewBuilder("snapshot", opts)
		if err != nil {
			t.Fatal(err)
		}
		project.Files["checks/index.d.ts"] = ""
		for _, d := range []cg.Document{
			{Path: "use.ts", Content: []byte(src)},
			{Path: "model.ts", Content: []byte(`export interface Row { id: number }
export function run(): Row { return {id: 1} }`)},
		} {
			facts, err := b.Extract(t.Context(), d)
			if err != nil {
				t.Fatal(err)
			}
			if err := b.Add(facts); err != nil {
				t.Fatal(err)
			}
		}
		g, report, err := b.Build(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(report.Documents, []string{"model.ts", "use.ts"}) {
			t.Fatal(report.Documents)
		}
		var opaque bool
		for _, d := range report.Diagnostics {
			if d.Location.Path == "use.ts" && d.Location.Line <= 3 {
				t.Errorf("%v: unexpected gap: %+v", level, d)
			}
			if d.Location.Line == 4 && d.Message == "equal" {
				opaque = true
			}
		}
		if !opaque {
			t.Fatalf("shadowed receiver lost its diagnostic: %+v", report.Diagnostics)
		}
		for _, n := range g.Nodes() {
			if n.Location != nil && !slices.Contains(report.Documents, n.Location.Path) {
				t.Fatalf("library node: %+v", n)
			}
		}
		for _, x := range []struct {
			kind cg.NodeKind
			name string
			use  cg.RelationKind
		}{{cg.Property, "Row.id", cg.Reads}, {cg.Function, "run", cg.Calls}} {
			targets := g.Find("model.ts", x.kind, x.name)
			if len(targets) != 1 || len(g.RelationsTo(targets[0].ID, x.use)) != 1 {
				t.Errorf("%v: missing local %s dependency on %s", level, x.use, x.name)
			}
		}
	}
}

func TestProjectInputs(t *testing.T) {
	p := &cg.TypeScriptLibrary{Files: map[string]string{"lib/index.d.ts": "export {}"}}
	for _, rc := range []cg.Component{
		{Root: ".", TypeScriptLibrary: &cg.TypeScriptLibrary{Files: map[string]string{"lib/index.ts": "export {}"}}},
		{Root: ".", TypeScriptLibrary: &cg.TypeScriptLibrary{Files: map[string]string{"../app.d.ts": "export {}"}}},
		{Root: ".", TypeScriptLibrary: &cg.TypeScriptLibrary{Roots: []string{"missing.d.ts"}}},
		{Root: ".", TypeScriptLibrary: p, TypeScriptProvider: tsgo.New(*p)},
		{Root: "../app", TypeScriptLibrary: p},
	} {
		if _, err := cg.NewBuilder("invalid", cg.Options{Components: []cg.Component{rc}}); err == nil {
			t.Fatal("accepted invalid project", rc)
		}
	}
	opts := cg.Options{MaxEvidence: 2, Components: []cg.Component{{Root: ".", TypeScriptLibrary: p, TypeScriptDeclarations: &cg.TypeScriptDeclarations{Globals: map[string]cg.DeclarationBinding{"runtime": {Value: "?"}}}}}}
	if _, err := cg.NewBuilder("budget", opts); !errors.Is(err, cg.ErrBuildBudget) {
		t.Fatal(err)
	}
}

// +case=Repeated ambient variables can share a declaration type and namespace.
// An optional property proves its read, without proving callback dispatch.
// +link=component://docs/languages.md#声明环境
func TestDependencyPropertyOrigins(t *testing.T) {
	const src = `export function run() {
  runtime.settings
  runtime.settings.label
  runtime.settings["label"]
  runtime.settings.notify?.()
  runtime.settings.missing
  conflict.settings
  runtime.settings.label = "value"
}
export function shadow(runtime: any) { return runtime.settings }
declare const mixed: Settings | { label?: number }
mixed.label`
	project := cg.TypeScriptLibrary{
		Files: map[string]string{
			"env/globals.d.ts": `interface Settings { label?: string; notify?: () => void }
interface Runtime { settings: Settings }
declare var runtime: Runtime
declare var conflict: Runtime`,
			"env/extensions.d.ts": `export {}
declare global {
  var runtime: Runtime
  namespace runtime { type Label = string }
  var conflict: { other: number }
}`,
		}, Roots: []string{"env/globals.d.ts", "env/extensions.d.ts"},
	}
	for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
		g, report, err := cg.Build(t.Context(), "ambient", []cg.Document{{Path: "app.ts", Content: []byte(src)}}, cg.Options{Level: level, Components: []cg.Component{{Root: ".", TypeScriptLibrary: &project}}})
		if err != nil {
			t.Fatal(err)
		}
		gaps := map[int]string{5: "notify", 8: "label"}
		if level == cg.O2 {
			gaps[6] = "missing"
			gaps[7] = "settings"
			gaps[10] = "settings"
			gaps[12] = "label"
		}
		for _, d := range report.Diagnostics {
			if d.Code == "dynamic_reference" {
				if d.Location.Line != 10 || d.Reason != "dynamic_receiver" {
					t.Errorf("unexpected dynamic reference: %+v", d)
				}
			} else if d.Location.Line == 10 || d.Code != "unresolved_reference" && d.Code != "dynamic_call" {
				continue
			}
			if gaps[d.Location.Line] == d.Message {
				delete(gaps, d.Location.Line)
			} else if d.Location.Line >= 2 && d.Location.Line <= 4 {
				t.Errorf("%v unexpected diagnostic %+v", level, d)
			}
		}
		if len(gaps) != 0 {
			t.Errorf("%v missing gaps %v, got %+v", level, gaps, report.Diagnostics)
		}
		for _, n := range g.Nodes() {
			if n.Location != nil && n.Location.Path != "app.ts" {
				t.Errorf("dependency endpoint %+v", n)
			}
		}
	}
}

// +case=An ambient type and an ambient value are separate lookups even
// when there are no member queries. A local binding still owns its uses.
// +link=component://docs/languages.md#声明环境
func TestDependencyNames(t *testing.T) {
	const src = `export const first = buildID
export type Unit = RuntimeInfo
export const wrong = RuntimeInfo
export const missing = unknownID
export function run(buildID: number) { return buildID }`
	p := &cg.TypeScriptLibrary{
		Files: map[string]string{"env/index.d.ts": "declare const buildID: string; interface RuntimeInfo { label: string }"},
		Roots: []string{"env/index.d.ts"},
	}
	_, report, err := cg.Build(t.Context(), "names", []cg.Document{{Path: "app.ts", Content: []byte(src)}}, cg.Options{Level: cg.O2, Components: []cg.Component{{Root: ".", TypeScriptLibrary: p}}})
	if err != nil {
		t.Fatal(err)
	}
	var gaps []string
	for _, d := range report.Diagnostics {
		if d.Code == "unresolved_reference" {
			gaps = append(gaps, d.Message)
		}
	}
	if !slices.Equal(gaps, []string{"RuntimeInfo", "unknownID"}) {
		t.Fatalf("unexpected name gaps: %+v", report.Diagnostics)
	}
}

// +case=Nested components may resolve the same global to different types
// while retaining calls into an imported repository document.
// +link=component://docs/build.md
func TestComponentLibraries(t *testing.T) {
	component := func(root, result string) cg.Component {
		return cg.Component{Root: root, TypeScriptLibrary: &cg.TypeScriptLibrary{
			Files: map[string]string{"env.d.ts": "declare function read(): " + result},
			Roots: []string{"env.d.ts"},
		}}
	}
	docs := []cg.Document{
		{Path: "model.ts", Content: []byte("export function shared() {return 1}")},
		{Path: "app/a.ts", Content: []byte(`import {shared} from "../model"; shared(); read().trim(); read().toFixed()`)},
		{Path: "app/nested/b.ts", Content: []byte(`import {shared} from "../../model"; shared(); read().trim(); read().toFixed()`)},
	}
	for _, components := range [][]cg.Component{
		{component("app", "string"), component("app/nested", "number")},
		{component("app/nested", "number"), component("app", "string")},
	} {
		g, report, err := cg.Build(t.Context(), "roots", docs, cg.Options{Components: components})
		if err != nil {
			t.Fatal(err)
		}
		missing := map[string]string{"app/a.ts": "toFixed", "app/nested/b.ts": "trim"}
		for _, d := range report.Diagnostics {
			if d.Message == "trim" || d.Message == "toFixed" {
				if missing[d.Location.Path] != d.Message {
					t.Errorf("wrong library: %+v", d)
				}
				delete(missing, d.Location.Path)
			}
		}
		if len(missing) != 0 {
			t.Errorf("missing diagnostics %v: %+v", missing, report.Diagnostics)
		}
		targets := g.Find("model.ts", cg.Function, "shared")
		if len(targets) != 1 || len(g.RelationsTo(targets[0].ID, cg.Calls)) != 2 || len(report.Documents) != len(docs) {
			t.Fatalf("lost source calls or admitted a library: %+v", report)
		}
	}
}
