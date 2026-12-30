package semantics_test

import (
	"slices"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Array joins and index proofs carry targets through an imported factory.
// The caller has no direct import of the model, even in the directory graph.
// +link=component://docs/compiler/analysis.md#数组元素类型
func TestTypeScriptArrayInference(t *testing.T) {
	const model = `export class A { save() {} onlyA() {} }
export class B { save() {} }`
	const api = `import { A, B } from "../model/items"
export function list(): readonly A[] | undefined { throw 0 }
export function a() { return new A() }
export function b() { return new B() }
export function choose(flag: boolean) { if (flag) return []; return [a()] }
export async function load(flag: boolean) { return flag ? [a()] : [] }
export function index(): number { return 0 }
export function first<T>(xs: T[]): T { return xs[0] }
export class Source { map(fn: (x: A, k: string) => void) {} }`
	const head = `import { list, a, b, choose, load, index, first, Source } from "../api/list"
export async function run(i: number, key: string, flag: boolean, missing: unknown, source: Source) {
  const xs = list() ?? [];
`
	one := []string{"A.save"}
	both := []string{"A.save", "B.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"before insert", "const q=[]; q[i].save(); q.push(a())", nil},
		{"insert after return", "const q=[]; q.push(a()); if(flag){return; q.push(b())} q[i].save()", one},
		{"insert copy", "const q=[]; q.push(a()); const copy=[...q]; q.push(b()); copy[i].save()", one},
		{"insert partial", "const q=[]; q.push(a()); if(flag) q.push(missing()); q[i].save()", nil},
		{"insert fill", "const q=[]; q.push(a()); q.fill(b()); q[i].save()", nil},
		{"insert typed", "const q:ReturnType<typeof a>[]=[]; q.push(b()); q[i].save()", one},
		{"insert", "const q=[]; q.push(a()); q[0].save()", one},
		{"insert sort", "const q=[]; q.push(a()); q.sort((x,y)=>{x.save(); return 0})", one},
		{"insert loop", "const q=[]; for(const x of xs)q.push(x); q.map(v=>v.save())", one},
		{"insert choice", "const q=[]; if(flag)q.push(a()); else q.unshift(b()); q[i].save()", both},
		{"insert spread", "const q=[]; q.push(...xs,b()); q[i].save()", both},
		{"insert alias", "const q=[]; const other=q; q.push(a()); other.push(b()); q[i].save()", both},
		{"insert timing", "const q=[]; q.push(a()); q[i].save(); q.push(b())", one},
		{"insert reset", "let q=[]; q.push(a()); q=[]; q.push(b()); q[i].save()", []string{"B.save"}},
		{"insert unknown", "const q=[]; q.push(a(),missing); q[i].save()", nil},
		{"insert unknown key", "const q=[]; q.push(a()); q[i]=missing; q[i].save()", nil},
		{"insert capture", "const q=[]; q.push(a()); const f=()=>q.push(b()); q[i].save()", nil},
		{"insert overridden", "const q=[]; q.push=missing; q.push(a()); q[i].save()", nil},
		{"insert unrelated", "const q={push(x:unknown){}}; q.push(a()); q[i].save()", nil},
		{"fallback", "(list() ?? []).map(x => x.save())", one},
		{"for of", "for (const x of xs) x.save()", one},
		{"numeric parameter", "xs[i]?.save()", one},
		{"numeric result", "xs[index()].save()", one},
		{"literal alias", "const k = 0; xs[k].save()", one},
		{"callback index", "xs.forEach((x, k) => xs[k].save())", one},
		{"reduce index", "xs.reduce((sum, x, k) => { xs[k].save(); return sum }, 0)", one},
		{"declared method", "source.map((x, k) => xs[k].save())", nil},
		{"empty left", "(flag ? [] : xs)[i].save()", one},
		{"return", "choose(flag)[i].save()", one},
		{"async", "(await load(flag))[0].save()", one},
		{"generic", "first([a()]).save()", one},
		{"spread", "[...xs, ...[], a(), /* trailing */][i].save()", one},
		{"nested", "[[], [a()]][i][0].save()", one},
		{"heterogeneous", "[a(), b()][i].save()", both},
		{"different arrays", "(flag ? [a()] : [b()])[i].save()", both},
		{"partial member", "[a(), b()][i].onlyA()", nil},
		{"non array", "(flag ? a() : []).save()", nil},
		{"unknown branch", "(flag ? xs : missing)[i].save()", nil},
		{"unknown element", "[a(), missing][i].save()", nil},
		{"unknown spread", "[a(), ...missing][i].save()", nil},
		{"sparse", "[a(), ,][i].save()", nil},
		{"no elements", "[][i].save()", nil},
		{"recursive", "const ys = flag ? [a()] : ys; ys[i].save()", nil},
		{"unknown index", "xs[missing].save()", nil},
		{"string key", "xs[key].save()", nil},
		{"bigint", "xs[0n].save()", nil},
		{"array key", "xs[[i]].save()", nil},
		{"sort callback", "xs.slice().sort((x, y) => { xs[y].save(); return 0 })", nil},
		{"array annotation", "const ys: Missing = [a()]; ys[i].save()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

// +case=Mapping preserves the callback's output, including async and nested
// array layers. An unknown result must never fall back to the input element.
// +link=component://docs/compiler/analysis.md#回调返回类型
func TestTypeScriptArrayCallbackResults(t *testing.T) {
	const model = `export class Input { save() {} row: Row; children: Row[] }
export class Row { save() {} }
export class Other { save() {} }`
	const api = `import { Input, Row, Other } from "../model/items"
export type { Row, Other }
export function list(): Input[] { throw 0 }
export function convert(x: Input): Row { return new Row() }
export function other() { return new Other() }
export function expand(x: Input) { return [convert(x)] }
export class Custom { map(fn: (x: Input) => Row): Other[] { throw 0 } }`
	const head = `import { list, convert, other, expand, Custom } from "../api/list"
import type { Row, Other } from "../api/list"
export async function run(flag: boolean, custom: Custom) {
  const xs = list();
`
	input := []string{"Input.save"}
	row := []string{"Row.save"}
	other := []string{"Other.save"}
	both := []string{"Other.save", "Row.save"}
	for _, tc := range []struct {
		name, use string
		want      []string
	}{
		{"property", "xs.map(x => x.row)[0].save()", row},
		{"property array", "xs.flatMap(x => x.children)[0].save()", row},
		{"identity", "xs.map(x => x)[0].save()", input},
		{"chain", "xs.map(x => convert(x)).filter(x => flag).forEach(x => x.save())", row},
		{"named", "xs.map(convert)[0].save()", row},
		{"immutable alias", "const copy = convert; xs.map(copy)[0].save()", row},
		{"reaching copy", "let copy = convert; copy = other; xs.map(copy)[0].save()", other},
		{"callback alternatives", "let copy = convert; if (flag) copy = other; xs.map(copy)[0].save()", both},
		{"shadowed", "{const convert = other; xs.map(convert)[0].save()}", other},
		{"named inferred", "xs.flatMap(expand)[0].save()", row},
		{"function", "xs.map(function (x) { return convert(x) })[0].save()", row},
		{"nested body", "xs.map(x => { function ignored() { return x }; return convert(x); return other() })[0].save()", row},
		{"branches", "xs.map(x => { if (flag) return convert(x); return other() })[0].save()", both},
		{"annotation", "xs.map((x): Row => { throw 0 })[0].save()", row},
		{"explicit map", "xs.map<Other>(x => convert(x))[0].save()", other},
		{"explicit flatMap", "xs.flatMap<Other[]>(x => [[convert(x)]])[0][0].save()", other},
		{"unknown annotation", "xs.map((x): Missing => convert(x))[0].save()", nil},
		{"unknown explicit", "xs.map<Missing>(x => convert(x))[0].save()", nil},
		{"no callback", "xs.map<Row>()[0].save()", nil},
		{"map retains layer", "xs.map(x => [convert(x)])[0][0].save()", row},
		{"map never flattens", "xs.map(x => [convert(x)])[0].save()", nil},
		{"flatMap array", "xs.flatMap(x => flag ? [convert(x)] : [])[0].save()", row},
		{"flatMap scalar", "xs.flatMap(x => convert(x))[0].save()", row},
		{"flatMap mixed", "xs.flatMap(x => flag ? [convert(x)] : other())[0].save()", both},
		{"flatMap nested", "xs.flatMap(x => [[convert(x)]])[0][0].save()", row},
		{"flatMap once", "xs.flatMap(x => [[convert(x)]])[0].save()", nil},
		{"async", "(await xs.map(async x => convert(x))[0]).save()", row},
		{"async not awaited", "xs.map(async x => convert(x))[0].save()", nil},
		{"async flatMap", "(await xs.flatMap(async x => [convert(x)])[0])[0].save()", row},
		{"unknown", "xs.map(x => missing(x))[0].save()", nil},
		{"incomplete", "xs.flatMap(x => flag ? [x] : missing(x))[0].save()", nil},
		{"recursive", "const ys = xs.map(() => ys[0]); ys[0].save()", nil},
		{"custom", "custom.map(x => convert(x))[0].save()", other},
		{"chained", "xs.map(x => x).flatMap(y => [convert(y)]).map(z => z)[0].save()", row},
	} {
		t.Run(tc.name, func(t *testing.T) { checkModelCalls(t, model, api, head+tc.use+"\n}", tc.want) })
	}
}

func checkModelCalls(t *testing.T, model, api, use string, want []string) {
	t.Helper()
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		for _, path := range []string{"app/use.ts", "app/use.tsx"} {
			docs := []cg.Document{
				{Path: "model/items.ts", Content: []byte(model)},
				{Path: "api/list.ts", Content: []byte(api)},
				{Path: path, Content: []byte(use)},
			}
			g, _, err := cg.Analyze(t.Context(), "model", docs, cg.Options{Level: level, Admission: cg.AnalysisAdmission()})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, rel := range g.Relations() {
				if rel.Location.Path != path || rel.Kind != cg.Calls {
					continue
				}
				target, _ := g.Node(rel.Target)
				if target.Name != "save" && target.Name != "onlyA" {
					continue
				}
				if target.Location.Path != "model/items.ts" || rel.Confidence != cg.Constrained {
					t.Fatalf("%s %s unexpected target %s %s", level, path, target.QualifiedName, rel.Confidence)
				}
				got = append(got, target.QualifiedName)
				checkDependencyEvidence(t, g, rel.ID)
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Fatalf("%s %s got %v, want %v", level, path, got, want)
			}
		}
	}
}
