package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=An anonymous callback has its own result key. The array use demands
// that result before dispatch, without adding a call to the callback itself.
// +link=component://docs/analysis.md#回调返回类型
func TestArrayCallbackDependencies(t *testing.T) {
	const src = `import { list, project } from "./api"
export function run() {
  const items = list()
  items.map(unused => unused)
  items.map(x => x.row)[0].save()
  items.map(project)[0].save()
}`
	const api = `export class Row { save() {} }
export interface Entry { row: Row }
export function list(): Entry[] { throw 0 }
export function project(entry: Entry) { return entry.row }`
	c := startProgram(t, map[string]string{"app.ts": src, "api.ts": api})
	span := func(token string) ir.Span {
		start := strings.LastIndex(src, token)
		return ir.Span{Start: start, End: start + len(token)}
	}
	callback := span("x => x.row")
	result := ir.ResultKey("app.ts", callback)
	unused := ir.ResultKey("app.ts", span("unused => unused"))
	named := ir.SourceLocation{Path: "app.ts", Span: span("project")}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		switch step.name {
		case "control flow":
			fn := c.Flow["app.ts"].Functions[callback]
			if !slices.Equal(fn.Returns, []ir.Span{span("x.row")}) || len(c.Values.Read(result)) != 0 {
				t.Fatal(fn)
			}
		case "callables":
			targets := c.Callables[named].Targets
			if len(targets) != 1 || targets[0].Path != "api.ts" {
				t.Fatal(targets)
			}
		case "inference":
			if _, ok := c.Values.Lookup(unused); ok {
				t.Fatal("unused callback result was evaluated")
			}
			out, ok := c.Values.Lookup(ir.ExpressionKey{Path: "app.ts", Span: span("items.map(x => x.row)")})
			if !ok || !slices.Contains(out.Inputs, result) || len(out.Types) != 1 || !slices.Equal(out.Types[0].Layers, []ir.TypeLayer{ir.ArrayLayer}) {
				t.Fatalf("map: %+v", out)
			}
			body, ok := c.Values.Lookup(result)
			if !ok || len(body.Types) != 1 || body.Types[0].Symbol.Anchor.Path != "api.ts" || body.Types[0].Symbol != out.Types[0].Symbol || len(c.Calls) != 0 {
				t.Fatal(body)
			}
		case "calls":
			for _, call := range c.CandidateCalls(c.Scope.Files["app.ts"]) {
				if call.NameSpan == named.Span || call.NameSpan == callback {
					t.Fatal("callback operand published as direct call", call)
				}
			}
			return
		}
	}
	t.Fatal("missing calls pass")
}
