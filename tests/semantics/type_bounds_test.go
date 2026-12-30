package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=The body sees the bound, while every caller keeps its own concrete result.
// +link=component://docs/compiler/analysis.md#泛型上界与成员查找
func TestTypeScriptTypeBounds(t *testing.T) {
	const model = `export interface Entity { save(): void }
export class Row { save() {} }
export interface Box<T> { current: T }
export interface Success { ok: true; value: string }
export interface Failure { ok: false; error: string }
export type Result = Success | Failure`
	const api = `import type { Entity as Base, Box, Result, Row } from "../model/types"
export function keep<T extends Base>(x: T): T { x.save(); return x } // Entity.save
function chain<T extends Base, U extends T>(x: U) { x.save() } // Entity.save
function nested<T extends Box<Base>>(x: T) { x.current.save() } // Entity.save
function rows<T extends Base[]>(xs: T) { xs[0].save() } // Entity.save
function mapped<T extends readonly Base[]>(xs: T) { xs.map(x => x.save()) } // Entity.save
function mappedResult<T extends Base[]>(xs: T) { xs.slice()[0].save() } // Entity.save
function each<T extends Base>(xs: T[]) { for (const x of xs) x.save() } // Entity.save
class Store<T extends Base> {
  saveOuter(x: T) { x.save() } // Entity.save
  saveInner<T extends Row>(x: T) { x.save() } // Row.save
}
function both<T extends Base & Box<Row>>(x: T) { x.current.save() } // Row.save
function known<T>(x: T & Base) { x.save() } // Entity.save
function forward<T extends Base>(x: T) { keep(x).save() } // Entity.save
function read<T extends Result>(r: T) { if (r.ok) return r.value; return r.error } // Success.value Failure.error
function open<T extends Result>(r: T) { return r.value }
function cycle<T extends U, U extends T>(x: T) { x.save() }
function missing<T extends Missing>(x: T) { x.save() }
function partial<T extends Base | Missing>(x: T) { x.save() }
function self<T extends Box<T> & Base>(x: T) { x.current.save() } // Entity.save
function plain<T = Base>(x: T) { x.save() }
function unbounded<Base>(x: Base) { x.save() }`
	const app = `import { keep } from "../api/lib"
import { Row } from "../model/types"
export const run = <T extends Row>(x: T) => x.save() // Row.save
export function test(row: Row, opaque: unknown) {
  keep(row).save() // Row.save
  keep<Row>(row).save() // Row.save
  keep(opaque).save()
  keep<unknown>(row).save()
}`
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		docs := []cg.Document{
			{Path: "model/types.ts", Content: []byte(model)},
			{Path: "api/lib.ts", Content: []byte(api)},
			{Path: "app/use.tsx", Content: []byte(app)},
		}
		g, _, err := cg.Analyze(t.Context(), "type-bounds", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
		if err != nil {
			t.Fatal(err)
		}
		var proof string
		for _, doc := range docs[1:] {
			lines := strings.Split(string(doc.Content), "\n")
			got := map[int][]string{}
			for _, rel := range g.Relations() {
				if rel.Location.Path != doc.Path || rel.Kind != cg.Calls && rel.Kind != cg.Reads {
					continue
				}
				target, _ := g.Node(rel.Target)
				if target.Name != "save" && target.Name != "value" && target.Name != "error" {
					continue
				}
				line := rel.Location.Line
				if target.Location.Path != "model/types.ts" || rel.Confidence != cg.Constrained {
					t.Errorf("%s %s unexpected %s %s %s", level, lines[line-1], target.Location.Path, target.QualifiedName, rel.Confidence)
				}
				if strings.Contains(lines[line-1], "function chain<") {
					proof = rel.ID
				}
				got[line] = append(got[line], target.QualifiedName)
			}
			for i, line := range lines {
				code, comment, _ := strings.Cut(line, " // ")
				want := strings.Fields(comment)
				slices.Sort(want)
				slices.Sort(got[i+1])
				if !slices.Equal(got[i+1], want) {
					t.Errorf("%s %s got %v, want %v", level, code, got[i+1], want)
				}
			}
		}
		checkDependencyEvidence(t, g, proof)
	}
}
