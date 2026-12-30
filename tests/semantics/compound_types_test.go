package semantics_test

import (
	"slices"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Compose the result of each member before selecting the next one, even
// when two different instantiations share the same property declaration.
// A shared result field can have two reads even when the method has no unique target.
// +link=component://docs/frontend/typescript.md#联合与交叉类型
func TestCompoundMemberChains(t *testing.T) {
	const model = `export interface Left { label: string; first: string }
export interface Right { label: number; second: number }
export interface Box<T> { item: T; rows: T[] }
export interface A { load(): Left }
export interface B { load(): Right }`
	const api = `import { Left, Right, Box, A, B } from "./model"
export type Both = Box<Left> & Box<Right>
export type Either = Box<Left> | Box<Right> | null
export type Reader = (A | B) & { id: string }
export type Masked = Omit<Left & Right, "first">
export function open(): Promise<Reader> { throw 0 }`
	const use = `import { Both, Either, Masked, open } from "./api"
interface Left { first: number }
export async function read(b: Both, e: Either, m: Masked, one: import("./model").A) {
 const r = await open()
 b.item.first
 b.item.second
 e?.item.label
 e?.item.first
 e?.rows[0].label
 r.load().label
 r.load().first
 r.id
 m.first
 m.second
 one.load().first
}`
	for _, ext := range []string{".ts", ".tsx"} {
		for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
			path := "use" + ext
			g, _, err := cg.Analyze(t.Context(), "compound", []cg.Document{
				{Path: "model.ts", Content: []byte(model)}, {Path: "api.ts", Content: []byte(api)}, {Path: path, Content: []byte(use)},
			}, cg.Options{Level: level})
			if err != nil {
				t.Fatal(err)
			}
			want := map[int][]string{
				5: {"Box.item", "Left.first"}, 6: {"Box.item", "Right.second"},
				7: {"Box.item", "Left.label", "Right.label"}, 8: {"Box.item"},
				9:  {"Box.rows", "Left.label", "Right.label"},
				10: {"Left.label", "Right.label"}, 11: {},
				12: {"id"}, 14: {"Right.second"}, 15: {"A.load", "Left.first"},
			}
			for _, r := range g.Relations() {
				if r.Location.Path != path || r.Location.Line < 5 || r.Kind != cg.Reads && r.Kind != cg.Calls {
					continue
				}
				n, _ := g.Node(r.Target)
				if n.Location.Path == path && n.Name == "r" {
					continue
				}
				line := r.Location.Line
				name := n.QualifiedName
				target := "model.ts"
				if n.Name == "id" {
					name = n.Name
					target = "api.ts"
				}
				idx := slices.Index(want[line], name)
				if idx < 0 || n.Location.Path != target || r.Confidence != cg.Constrained || (n.Name == "load") != (r.Kind == cg.Calls) {
					t.Errorf("%s %s line %d: unexpected %s %s %s %s", ext, level, line, r.Kind, n.QualifiedName, n.Location.Path, r.Confidence)
					continue
				}
				span := use[r.Location.StartByte:r.Location.EndByte]
				if r.Kind == cg.Calls && span != "one.load()" || r.Kind == cg.Reads && span != n.Name {
					t.Errorf("%s %s line %d: unexpected %s span %q for %s", ext, level, line, r.Kind, span, name)
				}
				want[line] = slices.Delete(want[line], idx, idx+1)
			}
			for line, targets := range want {
				if len(targets) > 0 {
					t.Errorf("%s %s line %d: missing %v", ext, level, line, targets)
				}
			}
		}
	}
}

// +case=A callee can read a property without proving dispatch to a method.
// Unknown branches, missing members and cycles cannot supply a partial proof.
func TestCompoundOperationBoundaries(t *testing.T) {
	const model = `export interface A { run(): void; shared: string }
export interface B { run: () => void; shared: string }
export interface C { other: number }
export type Loop = A | Loop`
	const use = `import { A, B, C, Loop } from "./model"
export function run(b:B, mix:A|B, partial:A|C, missing:A|Missing, loop:Loop) {
 b.run()
 mix.run()
 mix.shared = "ok"
 partial.shared
 missing.shared
 loop.shared
}`
	g, _, err := cg.Analyze(t.Context(), "ops", []cg.Document{{Path: "model.ts", Content: []byte(model)}, {Path: "use.ts", Content: []byte(use)}}, cg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	writes := []string{}
	fieldRead := false
	for _, r := range g.Relations() {
		if r.Location.Path != "use.ts" || r.Location.Line < 3 {
			continue
		}
		n, _ := g.Node(r.Target)
		if r.Kind == cg.Calls || r.Location.Line >= 6 && (r.Kind == cg.BindsTo || r.Kind == cg.Reads) {
			t.Errorf("unproven %s at line %d to %s", r.Kind, r.Location.Line, n.QualifiedName)
		}
		if r.Kind == cg.Writes {
			writes = append(writes, n.QualifiedName)
		}
		if r.Kind == cg.Reads && r.Location.StartByte == strings.Index(use, "b.run()")+2 && n.QualifiedName == "B.run" {
			fieldRead = true
		}
	}
	slices.Sort(writes)
	if !fieldRead || !slices.Equal(writes, []string{"A.shared", "B.shared"}) {
		t.Errorf("field read=%t, writes=%v", fieldRead, writes)
	}
}
