package tsgo_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/semantics/typescript/tsgo"
)

// +case=Changing only the virtual project rechecks the same source spans.
// A shadowed alias and opaque or invalid receivers keep their original gaps.
// +link=component://docs/compiler.md#编译器提供的接收者类型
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
			if err := b.SetResolutionContext(cg.ResolutionContext{TypeScriptProvider: provider}); err != nil {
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
	b, err := cg.NewBuilder("inputs", cg.Options{ResolutionContext: cg.ResolutionContext{TypeScriptProvider: provider}})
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
		if err := b.SetResolutionContext(cg.ResolutionContext{TypeScriptProvider: tsgo.New(project)}); err != nil {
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
			cg.Options{ResolutionContext: cg.ResolutionContext{TypeScriptProvider: tsgo.New(p)}})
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
		rc := cg.ResolutionContext{TypeScriptProvider: tsgo.New(tsgo.Project{}), Imports: []cg.ImportResolution{{
			Document: "bridge.ts", Import: f.Imports[0], Targets: targets, Confidence: cg.Exact, Basis: "fixture",
		}}}
		_, report, err := cg.Build(t.Context(), "targets", docs, cg.Options{ResolutionContext: rc})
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
