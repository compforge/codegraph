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
		opts := cg.Options{Level: level, ResolutionContext: cg.ResolutionContext{
			TypeScriptProject: &project,
			TypeScriptDeclarations: &cg.TypeScriptDeclarations{Modules: map[string]map[string]cg.DeclarationBinding{
				"checks": {"expect": {Value: "?", Call: "?"}},
			}},
		}}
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
	p := &cg.TypeScriptProject{Files: map[string]string{"lib/index.d.ts": "export {}"}}
	for _, rc := range []cg.ResolutionContext{
		{TypeScriptProject: &cg.TypeScriptProject{Files: map[string]string{"lib/index.ts": "export {}"}}},
		{TypeScriptProject: &cg.TypeScriptProject{Files: map[string]string{"../app.d.ts": "export {}"}}},
		{TypeScriptProject: &cg.TypeScriptProject{Roots: []string{"missing.d.ts"}}},
		{TypeScriptProject: p, TypeScriptProvider: tsgo.New(*p)},
		{TypeScriptProject: p, TypeScriptDeclarations: &cg.TypeScriptDeclarations{Root: "app"}},
	} {
		if _, err := cg.NewBuilder("invalid", cg.Options{ResolutionContext: rc}); err == nil {
			t.Fatal("accepted invalid project", rc)
		}
	}
	opts := cg.Options{MaxEvidence: 1, ResolutionContext: cg.ResolutionContext{TypeScriptProject: p, TypeScriptDeclarations: &cg.TypeScriptDeclarations{Globals: map[string]cg.DeclarationBinding{"runtime": {Value: "?"}}}}}
	if _, err := cg.NewBuilder("budget", opts); !errors.Is(err, cg.ErrBuildBudget) {
		t.Fatal(err)
	}
}
