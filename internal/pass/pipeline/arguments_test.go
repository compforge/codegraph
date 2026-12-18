package pipeline

import (
	"slices"
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Inference reads the actual expression before dispatch and keeps the shared signature symbolic.
// +link=component://docs/analysis.md#泛型实参推导
func TestTypeArgumentBeforeDispatch(t *testing.T) {
	const src = `import { id } from "./api"
class Item { save() {} }
export function run(item: Item) { id(item).save() }`
	c := startProgram(t, map[string]string{"app.ts": src, "api.ts": "export function id<T>(x: T): T { return x }"})
	site := func(name string) ir.SourceLocation {
		start := strings.LastIndex(src, name)
		return ir.SourceLocation{Path: "app.ts", Span: ir.Span{Start: start, End: start + len(name)}}
	}
	call := site("id(item)")
	for _, step := range c.passes() {
		if err := step.run(t.Context()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if step.name != "inference" {
			continue
		}
		key := ir.ExpressionKey{Path: call.Path, Span: call.Span, Role: ir.TypeArgument}
		value, ok := c.Values.Lookup(key)
		operand := ir.ExpressionKey{Path: call.Path, Span: site("item").Span}
		if !ok || len(value.Types) != 1 || value.Types[0].Symbol.Anchor.Path != "app.ts" || value.Types[0].Confidence != ir.Constrained || !slices.Contains(value.Inputs, operand) {
			t.Fatalf("type argument: %+v", value)
		}
		targets := c.Callables[site("id")].Targets
		if len(targets) != 1 {
			t.Fatal(targets)
		}
		sig := c.Signatures[targets[0].Ref]
		if len(sig.Constraints[0]) != 1 || sig.Constraints[0][0].Argument != 0 || sig.Parameters[0].Parameter.Owner.Path != "api.ts" || sig.Results[0].Parameter != sig.Parameters[0].Parameter {
			t.Fatalf("signature: %+v", sig)
		}
		if _, written := c.Scope.Files[call.Path].Values.TypeArguments[call.Span]; written || len(c.Calls) != 0 {
			t.Fatalf("written: %t, classified calls: %d", written, len(c.Calls))
		}
		return
	}
	t.Fatal("missing inference pass")
}
