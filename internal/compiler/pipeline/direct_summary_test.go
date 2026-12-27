package pipeline

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/internal/compiler/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=A call result alone supplies no value binding. The same document
// can contain both an admitted invocation and an unrelated use of the name.
// +link=component://docs/frontend/typescript.md#声明环境
func TestDirectSummaryCall(t *testing.T) {
	const src = "fetchLabel().trim(); const alias=fetchLabel; alias().trim(); fetchLabel`text`.trim(); new fetchLabel().trim(); obj.fetchLabel().trim(); function f(fetchLabel:any){ fetchLabel().trim() }"
	for _, root := range []string{".", "other"} {
		c := inferDeclarationContext(t, src, root, &pkg.TypeScriptDeclarations{Globals: map[string]pkg.DeclarationBinding{"fetchLabel": {Call: "string"}}})
		for _, receiver := range []string{"fetchLabel()", "alias()", "fetchLabel`text`", "new fetchLabel()", "obj.fetchLabel()", "fetchLabel().trim() }"} {
			start := strings.Index(src, receiver)
			if start < 0 {
				t.Fatal(receiver)
			}
			span := ir.Span{Start: start, End: start + len(strings.TrimSuffix(receiver, ".trim() }"))}
			got := c.Values.Read(ir.ExpressionKey{Path: "use.ts", Span: span})
			if receiver == "fetchLabel()" && root == "." {
				if len(got) != 1 || got[0].Intrinsic != ir.String {
					t.Fatalf("missing direct call result: %v", got)
				}
			} else if len(got) != 0 {
				t.Fatalf("root=%q unexpected result for %s: %v", root, receiver, got)
			}
		}
	}
}
