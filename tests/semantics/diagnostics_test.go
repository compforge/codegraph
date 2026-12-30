package semantics_test

import (
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Adding a module changes the import failure only for uses of the original import.
// +link=component://docs/analysis.md#诊断分类
func TestDiagnosticImportEvidence(t *testing.T) {
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		b, before, err := buildTestBuilder(t.Context(), "imports", []cg.Document{
			{Path: "main.ts", Content: []byte(`import {run as task} from "./lib"
export function entry() { task(); return task }
export function local(task: () => void) { task() }`)},
		}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.AddDocuments(t.Context(), cg.Document{Path: "lib.ts", Content: []byte("export const other = 1")}); err != nil {
			t.Fatal(err)
		}
		after, err := b.Wait(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		check := func(r analysis.GraphReport, failure string, category cg.DiagnosticCategory) {
			t.Helper()
			want := map[string]bool{"unresolved_import_binding": true, "unresolved_reference": true, "unresolved_call": true}
			shadowed := false
			for _, d := range r.Gaps() {
				if d.Location.Line == 3 {
					shadowed = true
					if d.ImportFailure != "" || d.Category() != cg.DiagnosticDynamic {
						t.Errorf("%s shadowed value: %+v", level, d)
					}
					continue
				}
				if !want[d.Code] {
					continue
				}
				if d.ImportFailure != failure || d.Category() != category || d.Code != "unresolved_import_binding" && d.Reason != "import_target_unknown" {
					t.Errorf("%s want %s, got %+v", level, category, d)
				}
				delete(want, d.Code)
			}
			if !shadowed || len(want) > 0 {
				t.Errorf("%s shadowed=%v missing %v in %+v", level, shadowed, want, r.Gaps())
			}
		}
		check(before, "module_not_loaded", cg.DiagnosticEnvironment)
		check(after, "export_not_bound", cg.DiagnosticInternal)
	}
}

// +case=Keep a failed receiver lookup separate from dispatch through a callback.
func TestDiagnosticDispatch(t *testing.T) {
	_, report, err := cg.Analyze(t.Context(), "calls", []cg.Document{
		{Path: "main.ts", Content: []byte(`function entry(x: unknown, cb: () => void, path: string) { x.start(); cb(); import(path) }`)},
		{Path: "main.go", Content: []byte("package main;func(x Missing) M(){}")},
	}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]cg.DiagnosticCategory{"start": cg.DiagnosticUnknown, "cb": cg.DiagnosticDynamic, "path": cg.DiagnosticDynamic, "Missing": cg.DiagnosticInternal}
	for _, d := range report.Gaps() {
		if d.Code != "dynamic_call" && d.Code != "unresolved_import" && d.Code != "unresolved_receiver" {
			continue
		}
		if category, ok := want[d.Message]; ok {
			if d.Category() != category || d.Message == "start" && (d.Reason != "receiver_type_unknown" || d.Status != cg.StatusDynamic) {
				t.Errorf("want %s, got %+v", category, d)
			}
			delete(want, d.Message)
		}
	}
	if len(want) > 0 {
		t.Fatalf("missing %v in %+v", want, report.Gaps())
	}
}

// +case=Only a named re-export proves an outside boundary. A wildcard alone cannot name a target.
func TestDiagnosticReexportBoundary(t *testing.T) {
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		_, r, err := cg.Analyze(t.Context(), "exports", []cg.Document{
			{Path: "main.ts", Content: []byte(`import {read, absent, maybe} from "./api"
export function entry(){ return [read, absent, maybe] }`)},
			{Path: "api.ts", Content: []byte(`export * from "./bridge"
export * from "node:os"`)},
			{Path: "bridge.ts", Content: []byte(`export {readFile as read} from "node:fs"
export {absent} from "./missing"`)},
		}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]cg.DiagnosticCategory{"read": cg.DiagnosticExternal, "absent": cg.DiagnosticEnvironment, "maybe": cg.DiagnosticUnknown}
		for _, d := range r.Gaps() {
			if d.Location.Path != "main.ts" || d.Code != "unresolved_reference" {
				continue
			}
			if d.Category() != want[d.Message] {
				t.Errorf("%s expected %s for %+v", level, want[d.Message], d)
			}
			delete(want, d.Message)
		}
		if len(want) > 0 {
			t.Errorf("%s missing %v in %+v", level, want, r.Gaps())
		}
	}
}

// +case=An explicit any is dynamic only while the checker still sees it at the use site.
// +link=component://docs/analysis.md#诊断分类
func TestDynamicReceiver(t *testing.T) {
	const src = `import {missing} from "./absent"
interface User {id: number}
function isUser(x: any): x is User {return true}
function read(raw:string, explicit:any, opaque:unknown, implicit) {
 const parsed = JSON.parse(raw)
 const alias = parsed
 alias.title = explicit.label;
 (opaque as any).value
 parsed.save()
 if (isUser(parsed)) return parsed.id
 missing.lost
 implicit.untyped
 opaque.blocked
}
function local(JSON: {parse(s:string): User}, raw:string) {
 const user = JSON.parse(raw)
 return user.id + user.absent
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		_, report, err := cg.Analyze(t.Context(), "dynamic", []cg.Document{{Path: "main.ts", Content: []byte(src)}}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"title": "dynamic_reference", "save": "dynamic_call"}
		var other map[string]bool
		if level == analysis.O2 {
			want["label"], want["value"] = "dynamic_reference", "dynamic_reference"
			other = map[string]bool{"lost": true, "untyped": true, "blocked": true, "absent": true}
		}
		for _, d := range report.Gaps() {
			if code, ok := want[d.Message]; ok {
				if d.Code != code || d.Reason != "dynamic_receiver" || d.Status != cg.StatusDynamic || d.Category() != cg.DiagnosticDynamic {
					t.Errorf("%v: %+v", level, d)
				}
				delete(want, d.Message)
			} else if d.Category() == cg.DiagnosticDynamic || d.Message == "id" {
				t.Errorf("%v: unexpected %+v", level, d)
			} else {
				delete(other, d.Message)
			}
		}
		if len(want)+len(other) != 0 {
			t.Errorf("%v missing %v %v: %+v", level, want, other, report.Gaps())
		}
	}
}

// +case=Only the wrapper that returns the decoded value carries its
// dynamic origin. The wrapper call itself still has a repository target.
// +link=component://docs/static-analysis-limits.md#反序列化与显式-any
func TestDynamicDecodeResult(t *testing.T) {
	const lib = `export function read(raw: string) { return JSON.parse(raw) }
export function typed(raw: string) { return JSON.parse(raw) as { id: number } }`
	const app = `import { read, typed } from "./lib"
export function run(raw: string) {
  const value = read(raw)
  value["title"]
  for (const row of value.rows) row.save()
  return typed(raw).id
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, report, err := cg.Analyze(t.Context(), "decoded", []cg.Document{{Path: "app.ts", Content: []byte(app)}, {Path: "lib.ts", Content: []byte(lib)}}, cg.Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]bool{"save": true}
		if level == analysis.O2 {
			want["title"], want["rows"] = true, true
		}
		for _, d := range report.Gaps() {
			if d.Location.Path != "app.ts" || !want[d.Message] || d.Reason != "dynamic_receiver" || d.Category() != cg.DiagnosticDynamic {
				t.Errorf("%v unexpected diagnostic: %+v", level, d)
			}
			delete(want, d.Message)
		}
		if len(want) != 0 {
			t.Errorf("%v missing dynamic diagnostics %v", level, want)
		}
		calls := 0
		for _, r := range g.Relations() {
			if r.Kind == cg.Calls && r.Location.Path == "app.ts" {
				target, _ := g.Node(r.Target)
				if target.Location.Path != "lib.ts" || (target.Name != "read" && target.Name != "typed") {
					t.Errorf("unexpected call target %v", target)
				}
				calls++
			}
		}
		if calls != 2 {
			t.Errorf("%v got %d calls", level, calls)
		}
	}
}
