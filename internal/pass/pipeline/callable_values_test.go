package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=An extracted method depends on its receiver before calls are
// published. A signature-only parameter supplies a result without a target.
// +link=component://docs/analysis.md#函数值绑定
func TestCallableValueInference(t *testing.T) {
	const src = `import {Service, Row} from "./model"
export function run(s:Service<Row>, task:()=>Row) {
  const f=s.load
  f().save()
  task().save()
}`
	const model = `export interface Service<T>{load():T}
export class Row{save(){}}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	site := func(token string) ir.SourceLocation {
		start := strings.LastIndex(src, token)
		return ir.SourceLocation{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(token)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		switch step.name {
		case "callables":
			b := c.Callables[site("f")]
			if len(b.Operands) != 1 || b.Operands[0] != site("s.load") || len(b.Targets) != 0 || len(c.Selections) != 0 {
				t.Fatalf("method copy: %+v", b)
			}
			if _, ok := c.Callables[site("task")]; ok {
				t.Fatal("signature supplied a target")
			}
		case "inference":
			if len(c.Calls) != 0 {
				t.Fatal("calls published before inference")
			}
			key := func(token string) ir.ExpressionKey { return ir.ExpressionKey{Path: "app.ts", Span: site(token).Span} }
			value := c.Values.Read(key("s.load"))
			if len(value) != 1 || len(value[0].Bindings) == 0 || c.Index.Entities[value[0].Symbol.Anchor].Name != "load" {
				t.Fatalf("unbound method: %+v", value)
			}
			for call, source := range map[string]string{"f()": "s.load", "task()": "task"} {
				fact, ok := c.Values.Lookup(key(call))
				if !ok || !slices.Contains(fact.Inputs, key(source)) || len(fact.Types) != 1 || c.Index.Entities[fact.Types[0].Symbol.Anchor].Name != "Row" {
					t.Fatalf("%s: %+v", call, fact)
				}
			}
			return
		}
	}
	t.Fatal("missing inference")
}
