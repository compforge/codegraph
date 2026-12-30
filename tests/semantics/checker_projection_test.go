package semantics_test

import (
	"errors"
	"strings"
	"testing"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=TypeScript owns instantiation, projection and narrowing. The selected
// declaration must survive lowering at both analysis levels. Unknown and
// ambiguous operands must not pick a same-named repository method.
// +link=component://docs/compiler/analysis.md#表达式值类型与绑定
func TestCheckerMemberProjection(t *testing.T) {
	const model = `export class Item { save() {} }
export class Other { save() {} }
export class Job {
    readonly run = () => new Item().save()
    readonly stop = async function() {}
    callback!: () => void
    replaceable = () => new Other().save()
}
export function head<T>(items: T[]): T {return items[0]}
export function unpack<T>(x: {value: T}) {return x.value}
export function identity<T>(x:T) {return x}
export function constrained<T extends Item>(x:T) {x.save();return x}`
	const prelude = `import {Item,Other,Job,head,unpack,identity,constrained} from "../lib/model"
type Unbox<T> = T extends {value:infer V} ? V : never
type Choose = {kind:"item"; value:Item} | {kind:"other"; value:Other}
type Arguments = Parameters<(tag:string, ...args:[Item, Other])=>void>
declare const tag: Choose, item:Item, other:Other, job:Job
declare const maybe:Item|null, opaque:unknown, dynamic:any
declare const table:Record<string,Item>, collection:Map<string,Item>
declare const pending:Promise<Item>, iterator:AsyncIterable<Item>
declare const args:Arguments, unboxed:Unbox<{value:Item}>
export async function use() {
`
	cases := []struct{ expr, want string }{
		{"head([item]).save()", "Item.save"},
		{"head([other]).save()", "Other.save"},
		{"unpack({value:item}).save()", "Item.save"},
		{"identity(item).save()", "Item.save"},
		{"constrained(item).save()", "Item.save"},
		{"unboxed.save()", "Item.save"},
		{"args[1].save()", "Item.save"},
		{"args[2].save()", "Other.save"},
		{"table['entry'].save()", "Item.save"},
		{"[...[item]][0].save()", "Item.save"},
		{"[[item]].flat()[0].save()", "Item.save"},
		{"[item].map(x => x.save())", "Item.save"},
		{"[item].reduce<Other>((acc, x) => acc, other).save()", "Other.save"},
		{"Array.from(collection.values())[0].save()", "Item.save"},
		{"Object.values(table).map(x => x)[0].save()", "Item.save"},
		{"(await pending).save()", "Item.save"},
		{"(await Promise.all([pending, other] as const))[1].save()", "Other.save"},
		{"for await (const row of iterator) row.save()", "Item.save"},
		{"if (tag.kind === 'item') tag.value.save()", "Item.save"},
		{"if (tag.kind !== 'item') tag.value.save()", "Other.save"},
		{"if (maybe) maybe.save()", "Item.save"},
		{"({...tag, value:item}).value.save()", "Item.save"},
		{"const {kind, ...rest} = {kind:0, item}; rest.item.save()", "Item.save"},
		{"tag.value.save()", ""},
		{"opaque.save()", ""},
		{"dynamic.save()", ""},
		{"job.run()", "Job.run.=>"},
		{"job.stop()", "Job.stop.function"},
		{"job.callback()", ""},
		{"job.replaceable()", ""},
	}
	var src strings.Builder
	src.WriteString(prelude)
	for _, tc := range cases {
		src.WriteString(tc.expr + ";\n")
	}
	src.WriteString("}")
	docs := []cg.Document{{Path: "lib/model.ts", Content: []byte(model)}, {Path: "app/use.ts", Content: []byte(src.String())}}
	for _, level := range []analysis.Level{analysis.O1, analysis.O2} {
		opts := cg.Options{Level: level, Admission: cg.AnalysisAdmission()}
		g, _, err := cg.Analyze(t.Context(), "checker-projection", docs, opts)
		if err != nil {
			t.Fatal(err)
		}
		first := strings.Count(prelude, "\n") + 1
		got := make([]string, len(cases))
		for _, rel := range g.Relations() {
			if rel.Kind != cg.Calls || rel.Location.Path != "app/use.ts" {
				continue
			}
			target, _ := g.Node(rel.Target)
			switch target.Name {
			case "save", "run", "stop", "callback", "replaceable", "=>", "function":
			default:
				continue
			}
			i := rel.Location.Line - first
			if i < 0 || i >= len(got) || target.Location.Path != "lib/model.ts" || got[i] != "" {
				t.Fatalf("%v: unexpected edge %+v to %+v", level, rel, target)
			}
			got[i] = target.QualifiedName
			checkDependencyEvidence(t, g, rel.ID)
		}
		for i, tc := range cases {
			t.Run(string(level)+"/"+tc.expr, func(t *testing.T) {
				if got[i] != tc.want {
					t.Errorf("got %q, want %q", got[i], tc.want)
				}
			})
		}
		opts.Resources.Analysis.TypeSteps = 1
		var limit *cg.BuildBudgetError
		partial, _, err := cg.Analyze(t.Context(), "checker-budget", docs, opts)
		if partial != nil || !errors.As(err, &limit) || limit.Resource != "TypeSteps" {
			t.Fatalf("%v: expected atomic type budget failure, got %v", level, err)
		}
	}
}
