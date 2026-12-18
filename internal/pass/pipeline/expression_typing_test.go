package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=The target of an assertion and the operand of a contextual
// constraint are distinct solver inputs. Tuple slots stay demand-driven.
// +link=component://docs/analysis.md#表达式类型
func TestExpressionTypingInputs(t *testing.T) {
	const src = `import { Row, Other, first } from "./model"
export function run(raw: unknown) {
  const asserted = <Row>raw
  asserted.save()
  const checked = first() satisfies Row | Other
  checked.save()
  const pair = [raw, first()] as const
  pair[1].save()
}`
	const model = `export class Row {save(){}}
export class Other {save(){}}
export function first(): Row {throw 0}`
	c := startProgram(t, map[string]string{"app.ts": src, "model.ts": model})
	key := func(s string) ir.ExpressionKey {
		start := strings.Index(src, s)
		return ir.ExpressionKey{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(s)}}
	}
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatal(step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		asserted := key("<Row>raw")
		target := asserted
		target.Role = ir.TypeArgument
		checked := key("first() satisfies Row | Other")
		for _, tc := range []struct{ site, source ir.ExpressionKey }{
			{asserted, target}, {checked, key("first()")},
		} {
			fact, ok := c.Values.Lookup(tc.site)
			if !ok || !slices.Contains(fact.Inputs, tc.source) || len(fact.Types) != 1 || c.Index.Entities[fact.Types[0].Symbol.Anchor].Name != "Row" {
				t.Fatalf("expression %v: %+v", tc.site, fact)
			}
		}
		slot := key("[raw, first()]")
		slot.Role = ir.TypeArgument
		if _, ok := c.Values.Lookup(slot); ok {
			t.Fatal("unselected position evaluated")
		}
		slot.Slot = 1
		if values := c.Values.Read(slot); len(values) != 1 || c.Index.Entities[values[0].Symbol.Anchor].Name != "Row" {
			t.Fatalf("second position: %+v", values)
		}
		return
	}
	t.Fatal("missing inference pass")
}
