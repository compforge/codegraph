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

// +case=Only the unique value read at the immediate receiver can qualify a call.
// +link=component://docs/ir/README.md#使用位置完整性
func TestLinkReceiverReference(t *testing.T) {
	recv, member := ir.Span{Start: 0, End: 3}, ir.Span{Start: 4, End: 8}
	call := ir.Call{Name: "save", Receiver: "api", NameSpan: member, Span: ir.Span{End: 10}}
	f := Facts{
		MemberReceivers: map[ir.Span]ir.Span{member: recv},
		Calls:           []ir.Call{call, call},
		References: []ir.Reference{
			{Name: "api", Span: recv, Kind: pkg.UsesType},
			{Name: "api", Span: recv, Kind: ir.NameUse},
			{Name: "save", Receiver: "api", Span: member, Kind: ir.NameUse},
		},
	}
	f.Calls[1].ComputedReceiver = true
	LinkCallees(&f)
	if f.Calls[0].ReceiverReference != 2 || f.Calls[0].CalleeReference != 3 || f.Calls[1].ReceiverReference != 0 || f.References[1].Kind != ir.NameUse {
		t.Fatal(f.Calls, f.References)
	}
	f.References = append(f.References, f.References[1])
	LinkCallees(&f)
	if f.Calls[0].ReceiverReference != 0 || f.Calls[0].CalleeReference != 3 {
		t.Fatal("ambiguous receiver changed the member link", f.Calls)
	}
}
