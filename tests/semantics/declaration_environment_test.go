package semantics_test

import (
	"reflect"
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg"
)

func declarationOptions() cg.Options {
	return cg.Options{ResolutionContext: cg.ResolutionContext{TypeScriptDeclarations: &cg.TypeScriptDeclarations{
		Root: "app",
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
	}}}
}

// +case=External calls can return another receiver without publishing an
// external symbol. An independent argument and indexed result stay local.
// +link=component://docs/languages.md#声明环境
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
	for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
		for _, file := range []string{"app/index.ts", "app/index.tsx"} {
			opts := declarationOptions()
			opts.Level = level
			opts.Admission = cg.AnalysisAdmission()
			g, report, err := cg.Build(t.Context(), "decl", []cg.Document{{Path: "model.ts", Content: []byte(model)}, {Path: file, Content: []byte(use)}}, opts)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range report.Diagnostics {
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
			if level == cg.O2 {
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

// +case=Each declaration has a project and lexical scope. Uncertain returns
// and unknown members do not license another step in a chain.
// +link=component://docs/languages.md#声明环境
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
		_, r, err := cg.Build(t.Context(), "decl", []cg.Document{{Path: tc.path, Content: []byte(tc.source)}}, declarationOptions())
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range r.Diagnostics {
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
// +link=component://docs/languages.md#声明环境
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
	for _, level := range []cg.AnalysisLevel{cg.O1, cg.O2} {
		for _, file := range []string{"app/use.ts", "app/use.tsx"} {
			opts := declarationOptions()
			opts.Level = level
			d := opts.ResolutionContext.TypeScriptDeclarations
			d.Modules["tools"]["identity"] = cg.DeclarationBinding{Value: "?", Call: "?", Overloads: []cg.DeclarationSignature{{Min: 1, Max: 1, TypeParameter: 1, Identity: true, Result: "?"}}}
			d.Types["tool"] = cg.DeclarationMembers{Properties: map[string]string{"version": "string"}, Methods: map[string]string{"add": "this", "makeBase": "tool", "text": "string", "get": "?", "label": "?", "choice": "?"}, Overloads: map[string][]cg.DeclarationSignature{
				"get":    {{Min: 0, Max: 0, Result: "?", TypeParameter: 1}},
				"label":  {{Min: 0, Max: 0, Result: "string"}, {Min: 1, Max: 2, Result: "this"}},
				"choice": {{Min: 0, Max: 1, Result: "this"}, {Min: 1, Max: 2, Result: "tool"}},
			}}
			g, r, err := cg.Build(t.Context(), "propagation", []cg.Document{{Path: "app/lib/model.ts", Content: []byte(model)}, {Path: file, Content: []byte(use)}}, opts)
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
			for _, gap := range r.Diagnostics {
				if gap.Location.Path != file || gap.Location.Line < 11 {
					t.Errorf("%s %s line %d %s %s", level, gap.Location.Path, gap.Location.Line, gap.Message, gap.Reason)
				}
			}
		}
	}
}
