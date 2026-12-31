package syntax

import (
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=Only a unique callee token supplies a link. A type use at the same
// position, or a call on the resulting value, cannot supply one.
// +link=component://docs/ir/README.md#共享分析进展
func TestLinkCallees(t *testing.T) {
	at := ir.Span{Start: 1, End: 4}
	f := Facts{
		Calls:      []ir.Call{{Name: "run", NameSpan: at}, {NameSpan: at, CalleeExpression: at}},
		References: []ir.Reference{{Span: at, Kind: pkg.UsesType}, {Name: "run", Span: at, Kind: ir.NameUse}},
	}
	LinkCallees(&f)
	if f.Calls[0].CalleeReference != 2 || f.Calls[1].CalleeReference != 0 || f.References[1].Kind != ir.CallTargetUse || f.References[0].Kind != pkg.UsesType {
		t.Fatal(f.Calls, f.References)
	}
	f.References = append(f.References, f.References[1])
	LinkCallees(&f)
	if f.Calls[0].CalleeReference != 0 {
		t.Fatal("ambiguous callee inherited a binding")
	}
}
