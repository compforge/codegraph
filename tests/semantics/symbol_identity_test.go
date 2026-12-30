package semantics_test

import (
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=One imported type use resolves to both declaration sites and reads a property from each.
// +link=component://docs/ir/README.md#声明与符号身份
func TestMergedInterfaceAcrossDocuments(t *testing.T) {
	const model = "export interface Item { title:string }\nexport interface Item { id:number }"
	const app = "import {Item} from '../model/item'\nexport function run(v:Item){return [v.title,v.id]}"
	docs := []cg.Document{{Path: "model/item.ts", Content: []byte(model)}, {Path: "app/run.ts", Content: []byte(app)}}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			g, report, err := cg.Analyze(t.Context(), "merged", docs, cg.Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range report.Gaps() {
				if d.Code == "conflicting_binding" {
					t.Error(d)
				}
			}
			cross := 0
			for _, c := range report.Analysis.Resolutions {
				if c.Status == cg.StatusAmbiguous {
					t.Errorf("false ambiguity: %+v", c)
				}
				if c.Status == cg.StatusResolved && c.Origin == cg.OriginRepository {
					cross += c.CrossDocument
				}
			}
			if cross != 3 {
				t.Errorf("want one type use and two reads, got %+v", report.Analysis.Resolutions)
			}
			typeAt := strings.LastIndex(app, "Item")
			want := map[int]int{
				strings.Index(model, "Item"):     typeAt,
				strings.LastIndex(model, "Item"): typeAt,
				strings.Index(model, "title"):    strings.Index(app, "title"),
				strings.Index(model, "id"):       strings.Index(app, "id"),
			}
			imports := 0
			for _, r := range g.Relations() {
				if r.Location.Path != "app/run.ts" {
					continue
				}
				from, _ := g.Node(r.Source)
				to, _ := g.Node(r.Target)
				if r.Kind == cg.BindsTo && from.Kind == cg.TypeUse {
					imports++
					if to.Kind != cg.Import || r.Location.StartByte != typeAt || to.Location.Path != "app/run.ts" || r.Confidence != cg.Exact {
						t.Errorf("direct import: %+v -> %+v", r, to)
					}
				}
				if (r.Kind != cg.UsesType && r.Kind != cg.Reads) || to.Location == nil || to.Location.Path != "model/item.ts" {
					continue
				}
				if to.NameLocation == nil {
					t.Fatalf("missing name location: %+v", to)
				}
				at, ok := want[to.NameLocation.StartByte]
				kind, basis := cg.Reads, "typed_member"
				if at == typeAt {
					kind, basis = cg.UsesType, "imported_binding"
				}
				if !ok || from.Name != "run" || r.Location.StartByte != at || r.Kind != kind || r.Confidence != cg.Exact ||
					len(r.Evidence) != 1 || r.Evidence[0].Basis != basis || r.Evidence[0].Confidence != cg.Exact {
					t.Errorf("unexpected edge to %s: %+v", to.QualifiedName, r)
				}
				checkDependencyEvidence(t, g, r.ID)
				delete(want, to.NameLocation.StartByte)
			}
			if imports != 1 || len(want) != 0 {
				t.Errorf("direct imports=%d, missing declarations=%v", imports, want)
			}
		})
	}
}

// +case=Distinct symbols remain ambiguous even when one is split across declarations.
func TestAmbiguousInterfaceExports(t *testing.T) {
	docs := []cg.Document{
		{Path: "first.ts", Content: []byte("export interface Item {a:string}; export interface Item {b:number}")},
		{Path: "second.ts", Content: []byte("export interface Item {c:number}")},
		{Path: "both.ts", Content: []byte("export * from './first'; export * from './second'")},
		{Path: "app.ts", Content: []byte("import {Item} from './both'; export function run(v:Item){}")},
	}
	g, report, err := cg.Analyze(t.Context(), "ambiguous", docs, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ambiguous, targets := 0, 0
	for _, c := range report.Analysis.Resolutions {
		if c.Status == cg.StatusAmbiguous {
			ambiguous += c.CrossDocument
		}
	}
	for _, r := range g.Relations() {
		if r.Kind == cg.UsesType && r.Location.Path == "app.ts" {
			targets++
			if r.Confidence != cg.Constrained {
				t.Errorf("unexpected confidence: %+v", r)
			}
		}
	}
	if ambiguous != 1 || targets != 3 {
		t.Fatalf("ambiguous=%d, targets=%d, report=%+v", ambiguous, targets, report.Analysis.Resolutions)
	}
}

func TestMergedPropertyEvidence(t *testing.T) {
	const model = "export interface Item { title:string }; export interface Item { id:number }"
	for _, tc := range []struct {
		name, src, route string
		reads            int
	}{
		{"re-export", model, "api", 1},
		{"mixed declarations", model + "; export namespace Item {export const x=1}", "model", 1},
		{"repeated property", model + "; export interface Item {title:string}", "model", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docs := []cg.Document{
				{Path: "model.ts", Content: []byte(tc.src)},
				{Path: "api.ts", Content: []byte("export { Item } from './model'")},
				{Path: "app.ts", Content: []byte("import {Item} from './" + tc.route + "'; export function run(v:Item){return v.title}")},
			}
			g, _, err := cg.Analyze(t.Context(), "member", docs, cg.Options{})
			if err != nil {
				t.Fatal(err)
			}
			reads := 0
			for _, r := range g.Relations() {
				if r.Kind != cg.Reads || r.Location.Path != "app.ts" {
					continue
				}
				reads++
				target, _ := g.Node(r.Target)
				if target.QualifiedName != "Item.title" || r.Confidence != cg.Constrained {
					t.Errorf("unexpected property: %+v", r)
				}
			}
			if reads != tc.reads {
				t.Errorf("got %d reads, want %d", reads, tc.reads)
			}
		})
	}
}
