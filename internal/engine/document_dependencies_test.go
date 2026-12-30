package engine

import (
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/backend/graph"
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Navigation through a re-export and a direct call to its implementation prove different file edges.
// +link=component://docs/backend/graph.md
func TestDocumentImportProjection(t *testing.T) {
	docs := []Document{
		{Path: "app/use.ts", Content: []byte("import { run } from '../api/index'; export function start() { run() }")},
		{Path: "api/index.ts", Content: []byte("export { work as run } from '../lib/work'")},
		{Path: "lib/work.ts", Content: []byte("export function work() {}")},
	}
	var first map[string]pkg.Relation
	for _, admission := range []*AdmissionPolicy{nil, AnalysisAdmission()} {
		g, _, err := Analyze(t.Context(), "imports", docs, Options{Admission: admission})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]pkg.RelationKind{"app/use.ts -> api/index.ts": pkg.Imports, "api/index.ts -> lib/work.ts": pkg.Imports, "app/use.ts -> lib/work.ts": pkg.Calls}
		rows := query(t, g, "MATCH (a:Document)-[d:depends_on]->(b:Document) RETURN a.path AS a,b.path AS b,d", nil)
		got := map[string]pkg.Relation{}
		for _, row := range rows {
			pair := row["a"].(string) + " -> " + row["b"].(string)
			edge := row["d"].(pkg.Relation)
			got[pair] = edge
			if len(edge.SourceRelationIDs) != 1 || proofByID(t, g, edge.SourceRelationIDs[0]).Kind != want[pair] {
				t.Errorf("%s: expected one %s proof, got %v", pair, want[pair], edge.SourceRelationIDs)
			}
		}
		if len(got) != len(want) {
			t.Errorf("document edges %v, want %v", got, want)
		}
		if first == nil {
			first = got
		} else if !reflect.DeepEqual(first, got) {
			t.Error("navigation admission changed document evidence")
		}
		if n := len(query(t, g, "MATCH (:Directory)-[d:depends_on]->(:Directory) RETURN d", nil)); n != 3 {
			t.Errorf("directory edges = %d", n)
		}
		if n := len(query(t, g, "MATCH (:Function {name:'start'})-[c:calls {level:'symbol'}]->(:Function {name:'work'}) RETURN c", nil)); n != 1 {
			t.Errorf("symbol calls = %d", n)
		}
	}
}

// +case=File imports can prove a static dependency without a use. A Go package alone cannot identify a source file.
func TestDocumentImportEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, path, src, target, body string
		confidence                    pkg.Confidence
	}{
		{"side effect", "app.ts", "import './lib'", "lib.ts", "export const x = 1", pkg.Exact},
		{"unused", "app.ts", "import {x,y} from './lib'", "lib.ts", "export const x = 1, y = 2", pkg.Exact},
		{"type only", "app.ts", "import type {T} from './lib'", "lib.ts", "export interface T {}", pkg.Exact},
		{"star", "app.js", "export * from './lib'", "lib.js", "export function f() {}", pkg.Exact},
		{"package", "app.py", "import lib\n", "lib/__init__.py", "x = 1\n", pkg.Constrained},
		{"self", "app.js", "import './app'", "lib.js", "export function f() {}", ""},
		{"unresolved", "app.js", "import './absent'", "lib.js", "export function run() {}", ""},
		{"package only", "app.go", "package app\nimport _ \"example.org/app/lib\"", "lib/lib.go", "package lib\nfunc init() {}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, a := range []*AdmissionPolicy{nil, AnalysisAdmission()} {
				g, _, err := Analyze(t.Context(), "evidence", []Document{{Path: tc.path, Content: []byte(tc.src)}, {Path: tc.target, Content: []byte(tc.body)}}, Options{Admission: a, ModulePath: "example.org/app"})
				if err != nil {
					t.Fatal(err)
				}
				rows := query(t, g, "MATCH (a:Document)-[d:depends_on]->(b:Document) RETURN d", nil)
				if tc.confidence == "" {
					if len(rows) != 0 {
						t.Fatal("invented dependency", rows)
					}
					continue
				}
				if len(rows) != 1 {
					t.Fatalf("expected one dependency, got %v", rows)
				}
				d := rows[0]["d"].(pkg.Relation)
				if d.Source != graph.DocumentID(tc.path) || d.Target != graph.DocumentID(tc.target) || d.Confidence != tc.confidence || len(d.SourceRelationIDs) != 1 {
					t.Fatal(d)
				}
				proof := proofByID(t, g, d.SourceRelationIDs[0])
				if proof.Source != d.Source || proof.Kind != pkg.Imports || proof.Location.Path != tc.path ||
					len(proof.Evidence) != 1 || proof.Evidence[0].Location == nil || proof.Evidence[0].Location.Path != tc.target {
					t.Fatal(proof)
				}
			}
		})
	}
}

// +case=Direct expansion follows module imports. A module edge cannot complete a continuous declaration path.
func TestLocalImportExpansion(t *testing.T) {
	app := Document{Path: "app.js", Content: []byte("import './bridge'")}
	bridge := Document{Path: "bridge.js", Content: []byte("export * from './lib'")}
	lib := Document{Path: "lib.js", Content: []byte("export function work() {}")}
	for _, tc := range []struct {
		policy ExpansionPolicy
		seeds  []Document
		want   []string
	}{
		{DirectDependencies, []Document{app}, []string{bridge.Path}},
		{DirectDependents, []Document{lib}, []string{bridge.Path}},
		{BetweenSeeds, []Document{app, lib}, nil},
	} {
		_, report, err := AnalyzeLocal(t.Context(), "local", tc.seeds, DocumentExpansion{Policy: tc.policy, Candidates: []Document{bridge}, SourceKinds: []pkg.RelationKind{pkg.Imports}}, Options{Admission: AnalysisAdmission()})
		if err != nil || !slices.Equal(report.Added, tc.want) {
			t.Fatalf("%s: added %v, err %v", tc.policy, report.Added, err)
		}
	}
}

// +case=Calls and imports support one file edge. Removing the call retains only the direct module proof.
func TestDocumentMixedImportProofs(t *testing.T) {
	for _, tc := range []struct {
		suffix string
		kinds  []any
	}{
		{"", []any{"imports"}},
		{"export function start(){run()}", []any{"calls", "imports"}},
	} {
		g, _, err := Analyze(t.Context(), "mixed", []Document{
			{Path: "app.ts", Content: []byte("import {run} from './lib';" + tc.suffix)},
			{Path: "lib.ts", Content: []byte("export function run() {}")},
		}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		rows := query(t, g, "MATCH (:Document)-[d:depends_on]->(:Document) RETURN d.sourceKinds AS kinds, d", nil)
		if len(rows) != 1 || !reflect.DeepEqual(rows[0]["kinds"], tc.kinds) || len(rows[0]["d"].(pkg.Relation).SourceRelationIDs) != len(tc.kinds) {
			t.Fatalf("expected %v, got %v", tc.kinds, rows)
		}
	}
}

// +case=A concrete type argument can prove a dependency absent from the consumer's imports.
// +link=component://docs/frontend/README.md
func TestAppliedTypeDependency(t *testing.T) {
	docs := []Document{
		{Path: "app/read.ts", Content: []byte("import type { Result } from '../api/result'; export function read(r: Result) { return r.item.title }")},
		{Path: "api/result.ts", Content: []byte("import type { Row } from '../data/row'; interface Box<T> { item: T }; export type Result = Box<Row>")},
		{Path: "data/row.ts", Content: []byte("export interface Row { title: string }")},
	}
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		g, _, err := Analyze(t.Context(), "applied", docs, Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`MATCH (:Document {path:'app/read.ts'})-[d:depends_on]->(:Document {path:'data/row.ts'}) RETURN d`,
			`MATCH (:Directory {path:'app'})-[d:depends_on]->(:Directory {path:'data'}) RETURN d`,
		} {
			rows := query(t, g, q, nil)
			if level == analysis.O0 && len(rows) == 0 {
				continue
			}
			if level == analysis.O0 || len(rows) != 1 {
				t.Fatalf("%s %s: %v", level, q, rows)
			}
			ids := rows[0]["d"].(pkg.Relation).SourceRelationIDs
			if len(ids) != 1 {
				t.Fatalf("%s source relations: %v", level, ids)
			}
			proof := proofByID(t, g, ids[0])
			target, _ := g.Node(proof.Target)
			if proof.Kind != pkg.Reads || proof.Confidence != pkg.Constrained || proof.Location.Path != "app/read.ts" || target.QualifiedName != "Row.title" || len(proof.Evidence) == 0 || proof.Evidence[0].Basis != "typed_member" {
				t.Fatalf("%s unexpected proof: %+v", level, proof)
			}
		}
	}
}

// +case=Both projections retain the two declarations behind one union read.
// A branch-only field contributes no evidence.
// +link=component://docs/frontend/README.md
func TestCompoundTypeDependency(t *testing.T) {
	docs := []Document{
		{Path: "app/use.ts", Content: []byte("import { Item } from '../api/item'; function read(x: Item) { return [x.label, x.extra] }")},
		{Path: "api/item.ts", Content: []byte("import { A, B } from '../data/models'; export type Item = A | B")},
		{Path: "data/models.ts", Content: []byte("export interface A {label: string; extra: string} export interface B {label: number}")},
	}
	checkCompoundDependencies(t, docs, []string{"A.label", "B.label"})
}

// +case=The guard reads both tags. Only the surviving branch contributes
// the subsequent read to the document and directory projections.
// +link=component://docs/compiler/analysis.md
func TestDiscriminantDependency(t *testing.T) {
	docs := []Document{
		{Path: "app/use.ts", Content: []byte(`import { Item } from '../api/item'; function read(x: Item) { if(x.kind !== "a") return; return x.label }`)},
		{Path: "api/item.ts", Content: []byte("import { A, B } from '../data/models'; export type Item = A | B")},
		{Path: "data/models.ts", Content: []byte(`export interface A {kind: "a"; label: string} export interface B {kind: "b"; label: number}`)},
	}
	checkCompoundDependencies(t, docs, []string{"A.kind", "A.label", "B.kind"})
}

// +case=A caller without a model import depends on the returned model's
// member at both projection levels.
// +link=component://docs/compiler/analysis.md#函数摘要
func TestReturnInferenceDependency(t *testing.T) {
	docs := []Document{
		{Path: "app/use.ts", Content: []byte(`import { load } from "../api/item"; export function read() { return load().label }`)},
		{Path: "api/item.ts", Content: []byte(`import { Item } from "../data/models"; export function load() { return new Item() }`)},
		{Path: "data/models.ts", Content: []byte(`export class Item { label: string }`)},
	}
	checkCompoundDependencies(t, docs, []string{"Item.label"})
}

// +case=The callback's contextual parameter reaches a model outside the
// caller's imports, preserving member evidence at both projection levels.
// +link=component://docs/compiler/analysis.md#上下文类型
func TestContextualDependency(t *testing.T) {
	docs := []Document{
		{Path: "app/use.ts", Content: []byte(`import { visit } from "../api/item"; export function read() { visit(row => row.label) }`)},
		{Path: "api/item.ts", Content: []byte(`import { Item } from "../data/models"; export function visit(cb: (x: Item) => void) {}`)},
		{Path: "data/models.ts", Content: []byte(`export class Item { label: string }`)},
	}
	checkCompoundDependencies(t, docs, []string{"Item.label"})
}

// +case=The exported instance and the member it exposes belong to
// different documents. Both projection levels retain the direct read.
// +link=component://docs/compiler/analysis.md#声明类型
func TestDeclarationTypeDependency(t *testing.T) {
	docs := []Document{
		{Path: "app/use.ts", Content: []byte(`import { item } from "../api/item"; export function read() { return item.label }`)},
		{Path: "api/item.ts", Content: []byte(`import { Item } from "../data/models"; export const item = new Item()`)},
		{Path: "data/models.ts", Content: []byte(`export class Item { label: string }`)},
	}
	checkCompoundDependencies(t, docs, []string{"Item.label"})
}

func checkCompoundDependencies(t *testing.T, docs []Document, want []string) {
	t.Helper()
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		g, _, err := Analyze(t.Context(), "compound", docs, Options{Level: level})
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`MATCH (:Document {path:'app/use.ts'})-[d:depends_on]->(:Document {path:'data/models.ts'}) RETURN d`,
			`MATCH (:Directory {path:'app'})-[d:depends_on]->(:Directory {path:'data'}) RETURN d`,
		} {
			rows := query(t, g, q, nil)
			if level == analysis.O0 && len(rows) == 0 {
				continue
			}
			if level == analysis.O0 || len(rows) != 1 {
				t.Fatalf("%s %s: %v", level, q, rows)
			}
			var names []string
			for _, id := range rows[0]["d"].(pkg.Relation).SourceRelationIDs {
				proof := proofByID(t, g, id)
				target, _ := g.Node(proof.Target)
				if proof.Kind != pkg.Reads || proof.Confidence != pkg.Constrained || proof.Location.Path != "app/use.ts" || len(proof.Evidence) == 0 || proof.Evidence[0].Basis != "typed_member" {
					t.Fatalf("%s unexpected proof: %+v", level, proof)
				}
				names = append(names, target.QualifiedName)
			}
			slices.Sort(names)
			if !slices.Equal(names, want) {
				t.Errorf("%s %s: %v", level, q, names)
			}
		}
	}
}
