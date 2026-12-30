package engine

import (
	"errors"
	"reflect"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=The same immutable facts support structural, demand-driven and full
// builds. Only work selected by the plan counts against semantic limits.
// +link=component://docs/compiler/README.md#分析目标与执行计划
func TestAnalysisLevels(t *testing.T) {
	e := newTestExtractor(t, nil)
	facts := []Facts{
		extractTestFacts(t, e, "model.ts", `export class Item { send() {} }`),
		extractTestFacts(t, e, "use.ts", `import {Item} from "./model"
export function use(item: unknown, other: unknown) {
    let n = 0
    if (other instanceof Item) n++
    if (item instanceof Item) item.send()
    return n + n
}`),
	}
	build := func(opts Options) *graph.Graph { return buildTestFacts(t, "levels", opts, facts...) }
	full := build(Options{})
	outline := build(Options{Level: analysis.O0, Resources: ResourcePolicy{Analysis: AnalysisLimits{Uses: 1, TypeSteps: 1, FlowSteps: 1}}})
	cross := build(Options{Level: analysis.O1})
	a, b, c := full.Report().Analysis, outline.Report().Analysis, cross.Report().Analysis
	if a.Level != "O2" || b.Level != "O0" || c.Level != "O1" {
		t.Fatalf("unexpected levels %v %v %v", a, b, c)
	}
	if b.RawUses != a.RawUses || b.Uses != 0 || b.FlowSteps != 0 || b.TypeSteps != 0 || len(outline.Find("model.ts", pkg.Class, "Item")) != 1 {
		t.Fatalf("outline lost declarations or analyzed uses: %+v", b)
	}
	for _, node := range outline.Nodes() {
		if node.Kind.IsOccurrence() {
			t.Fatalf("unexpected outline use %+v", node)
		}
	}
	for _, rel := range outline.Relations() {
		if rel.Kind.IsDependency() || rel.Kind == pkg.BindsTo {
			t.Fatalf("unexpected outline edge %+v", rel)
		}
	}
	if c.RawUses != a.RawUses || c.FlowSteps >= a.FlowSteps || c.TypeSteps >= a.TypeSteps || c.Uses >= a.Uses || cross.Report().Nodes >= full.Report().Nodes {
		t.Fatalf("expected less work from same facts: full %+v, cross %+v", a, c)
	}
	calls := 0
	for _, rel := range cross.Relations() {
		if rel.Kind == pkg.Calls {
			target, _ := cross.Node(rel.Target)
			if target.QualifiedName != "Item.send" || target.Location.Path != "model.ts" {
				t.Fatal(rel)
			}
			calls++
		}
	}
	if calls != 1 {
		t.Fatalf("wanted one cross-file call, got %d", calls)
	}
	build(Options{Level: analysis.O1, Resources: ResourcePolicy{Analysis: AnalysisLimits{FlowSteps: c.FlowSteps, TypeSteps: c.TypeSteps, Uses: c.Uses}}})
	again := build(Options{Level: analysis.O2})
	if !reflect.DeepEqual(full.Nodes(), again.Nodes()) || !reflect.DeepEqual(full.Relations(), again.Relations()) {
		t.Fatal("analysis leaked into detached facts")
	}
}

func TestLevelLimits(t *testing.T) {
	for _, level := range []analysis.Level{"00", "O3", "invalid"} {
		if _, err := NewBatch("bad", Options{Level: level}); err == nil {
			t.Fatalf("unknown level %q accepted", level)
		}
	}
	docs := []Document{{Path: "use.ts", Content: []byte("function use(f: any){ f(); f() }")}}
	for _, tc := range []struct {
		level    analysis.Level
		limits   AnalysisLimits
		resource string
	}{
		{analysis.O0, AnalysisLimits{RawUses: 1}, "RawUses"},
		{analysis.O1, AnalysisLimits{FlowSteps: 1}, "FlowSteps"},
	} {
		g, _, err := Analyze(t.Context(), "level", docs, Options{Level: tc.level, Resources: ResourcePolicy{Analysis: tc.limits}})
		var budget *BuildBudgetError
		if g != nil || !errors.As(err, &budget) || budget.Resource != tc.resource {
			t.Fatalf("%s: %v", tc.level, err)
		}
	}
}

// +case=Cross-document evidence can depend on an intra-document loop,
// a module exit, a local alias, or a receiver declared in the same package.
func TestCrossDocumentTargets(t *testing.T) {
	for _, tc := range []struct {
		name  string
		docs  []Document
		calls int
	}{
		{"python", []Document{
			{Path: "one.py", Content: []byte("def run(): pass\n")},
			{Path: "two.py", Content: []byte("def run(): pass\n")},
			{Path: "bridge.py", Content: []byte("from one import run\nwhile flag:\n    from two import run\n")},
			{Path: "use.py", Content: []byte("from bridge import run\ndef use(): run()\n")},
		}, 2},
		{"tsx", []Document{
			{Path: "lib.ts", Content: []byte("export function a() {} export function b() {}")},
			{Path: "use.tsx", Content: []byte(`import {a,b} from "./lib"; export function use(flag:boolean){ let f=a; while(flag){ f(); f=b } }`)},
		}, 2},
		{"go", []Document{
			{Path: "api.go", Content: []byte("package p\ntype Client struct{}\nfunc (Client) Send(){}\nfunc New() Client{return Client{}}\n")},
			{Path: "use.go", Content: []byte("package p\nfunc Use(){ c:=New(); c.Send() }\n")},
		}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, admission := range []*AdmissionPolicy{nil, AnalysisAdmission()} {
				var want []pkg.Relation
				for _, level := range []analysis.Level{analysis.O2, analysis.O1} {
					g, _, err := Analyze(t.Context(), "calls", tc.docs, Options{Level: level, Admission: admission})
					if err != nil {
						t.Fatal(err)
					}
					var got []pkg.Relation
					for _, rel := range g.Relations() {
						if rel.Kind == pkg.Calls {
							got = append(got, rel)
						}
					}
					if len(got) != tc.calls {
						t.Fatalf("%s: expected %d calls, got %v", level, tc.calls, got)
					}
					if level == analysis.O2 {
						want = got
					} else if !reflect.DeepEqual(want, got) {
						t.Fatalf("calls changed: %v -> %v", want, got)
					}
				}
			}
		})
	}
}

// +case=A consumer looking for affected tests can follow Document dependencies
// at O1, including a test's side-effect import with no symbol reference.
// +link=component://docs/backend/query.md#从改动文件查找候选测试
func TestAnalysisLevelDocumentDependents(t *testing.T) {
	docs := []Document{
		{Path: "math.ts", Content: []byte("export function add() {}")},
		{Path: "helper.ts", Content: []byte("import { add } from './math'; add()")},
		{Path: "add.test.ts", Content: []byte("import './helper'")},
		{Path: "other.test.ts", Content: []byte("export function other() {}")},
	}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		g, _, err := Analyze(t.Context(), "tests", docs, Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		rows := query(t, g, `MATCH (dependent:Document)-[:depends_on*1..2]->(:Document {path:$path})
			RETURN DISTINCT dependent.path AS path ORDER BY path`, map[string]any{"path": "math.ts"})
		var paths []string
		for _, row := range rows {
			paths = append(paths, row["path"].(string))
		}
		want := []string{"add.test.ts", "helper.ts"}
		if level == analysis.O0 {
			want = nil
		}
		if !reflect.DeepEqual(paths, want) {
			t.Fatalf("%s document dependents: got %v, want %v", level, paths, want)
		}
	}
}

// +case=A library call transmits repository types without fabricating a
// declaration. The same selector on an unknown or user-defined receiver
// keeps its own resolution in both plans.
// +link=component://docs/compiler/README.md#仓内依赖与分析边界
func TestRepositoryBoundary(t *testing.T) {
	docs := []Document{
		{Path: "package.json", Content: []byte(`{"name":"fixture"}`)},
		{Path: "api.ts", Content: []byte(`export class Row { save() {} }
export interface Entry { row: Row }
export class Store { map() {} }`)},
		{Path: "app.ts", Content: []byte(`import { Entry, Store } from "./api"
import * as vendor from "vendor"
export function run(items: Entry[], store: Store, unknownValue: any) {
  items.map(x => x.row)[0].save()
  store.map()
  vendor.send()
  unknownValue.map()
}`)},
	}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		g, r, err := Analyze(t.Context(), "boundary", docs, Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Gaps()) != 1 || r.Gaps()[0].Code != "dynamic_call" || r.Gaps()[0].Location.Line != 7 || r.Gaps()[0].Origin != pkg.OriginUnknown || r.Gaps()[0].Status != pkg.StatusDynamic {
			t.Fatalf("%s: %+v", level, r.Gaps())
		}
		targets := map[string]int{}
		for _, rel := range g.Relations() {
			if rel.Kind != pkg.Calls {
				continue
			}
			target, _ := g.Node(rel.Target)
			if target.Location == nil || target.Location.Path != "api.ts" {
				t.Fatal(target)
			}
			targets[target.QualifiedName]++
		}
		if !reflect.DeepEqual(targets, map[string]int{"Row.save": 1, "Store.map": 1}) {
			t.Fatal(level, targets)
		}
		counts := map[pkg.TargetOrigin]int{}
		for _, c := range r.Analysis.Resolutions {
			if c.Status == pkg.StatusResolved {
				if c.Origin == pkg.OriginRepository && c.CrossDocument < 2 {
					t.Fatal(c)
				}
				counts[c.Origin] += c.Count
			}
		}
		if counts[pkg.OriginBuiltin] == 0 || counts[pkg.OriginExternal] == 0 || counts[pkg.OriginRepository] < 2 {
			t.Fatal(r.Analysis.Resolutions)
		}
		r.Analysis.Resolutions[0].Count = -1
		if g.Report().Analysis.Resolutions[0].Count < 0 {
			t.Fatal("report leaked mutable counters")
		}
	}
}

// +case=O1 can afford a local chain leading to a remote call without
// spending the same type budget on unrelated property reads.
// +link=component://docs/compiler/pipeline.md#成员读取的推导需求
func TestMemberReadBudget(t *testing.T) {
	docs := []Document{
		{Path: "types.ts", Content: []byte(`export class Row { save() {} }`)},
		{Path: "page.ts", Content: []byte(`import { Row } from "./types"
interface Page { item: Row; label: string }
export function render(unused: Page, page: Page) {
  unused.label
  page.item.save()
}`)},
	}
	build := func(level analysis.Level, steps int) (*graph.Graph, analysis.GraphReport, error) {
		return Analyze(t.Context(), "page", docs, Options{Level: level, Resources: ResourcePolicy{Analysis: AnalysisLimits{TypeSteps: steps}}})
	}
	_, full, err := build(analysis.O2, 0)
	if err != nil {
		t.Fatal(err)
	}
	cross, report, err := build(analysis.O1, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, b := report.Analysis, full.Analysis
	if a.OmittedMemberReads != 2 || b.OmittedMemberReads != 0 || a.TypeSteps <= 0 || a.TypeSteps >= b.TypeSteps || len(report.Gaps()) != 0 {
		t.Fatalf("O1=%+v O2=%+v diagnostics=%+v", a, b, report.Gaps())
	}
	var found bool
	for _, rel := range cross.Relations() {
		if rel.Kind == pkg.Calls {
			node, _ := cross.Node(rel.Target)
			found = node.QualifiedName == "Row.save" && node.Location.Path == "types.ts"
			break
		}
	}
	if !found {
		t.Fatal("missing remote call")
	}
	if _, _, err := build(analysis.O1, a.TypeSteps); err != nil {
		t.Fatal(err)
	}
	var budget *BuildBudgetError
	if g, _, err := build(analysis.O2, a.TypeSteps); g != nil || !errors.As(err, &budget) || budget.Resource != "TypeSteps" {
		t.Fatalf("expected a type limit failure, got %v", err)
	}
}

// +case=Resource defaults and worker count do not select a different plan or change graph evidence.
// +link=component://docs/analysis.md#构建预算
func TestResourcePolicy(t *testing.T) {
	requested := ResourcePolicy{Concurrency: 1, Analysis: AnalysisLimits{FlowSteps: 1000}}
	resolved, err := requested.Resolve()
	if err != nil || resolved.Analysis.FlowSteps != 1000 || resolved.Concurrency != 1 || resolved.MaxNodes <= 0 || requested.MaxNodes != 0 {
		t.Fatalf("resolve %+v: %+v, %v", requested, resolved, err)
	}
	for _, invalid := range []ResourcePolicy{{Concurrency: -1}, {MaxRelations: -1}, {Analysis: AnalysisLimits{FlowSteps: -1}}} {
		if _, err := invalid.Resolve(); err == nil {
			t.Fatalf("accepted %+v", invalid)
		}
	}
	docs := []Document{{Path: "a.go", Content: []byte("package p\nfunc A(){ B() }")}, {Path: "b.go", Content: []byte("package p\nfunc B(){}")}}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		build := func(policy ResourcePolicy) *graph.Graph {
			g, r, err := Analyze(t.Context(), "policy", docs, Options{Level: level, Resources: policy})
			if err != nil || r.Analysis.Level != level {
				t.Fatalf("%s: %+v, %v", level, r, err)
			}
			return g
		}
		parallel := resolved
		parallel.Concurrency = 2
		a, b := build(requested), build(parallel)
		if !reflect.DeepEqual(a.Nodes(), b.Nodes()) || !reflect.DeepEqual(a.Relations(), b.Relations()) || !reflect.DeepEqual(semanticReport(a.Report()), semanticReport(b.Report())) {
			t.Fatalf("worker-dependent output at %s", level)
		}
	}
}
