package ecmascript

import (
	"testing"

	"github.com/compforge/codegraph/internal/extension"
	"github.com/compforge/codegraph/internal/frontend/ecmascript/tsprogram"
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case=An empty projection blocks stale fallback. A missing proof leaves
// a selector open for later inference in the same component.
// +link=component://docs/frontend/typescript.md#成员选择与调用证据
func TestMemberLoweringEmptyProjection(t *testing.T) {
	f := ir.Facts{Path: "a.ts", Source: []byte("a.x; b.x")}
	g := ir.NewGraph(ir.NewAnalysisScope(map[string]ir.Facts{f.Path: f}), ir.Limits{})
	blocked := pkg.MemberSite{Path: f.Path, Name: "x", StartByte: 2, EndByte: 3, ReceiverEndByte: 1}
	pending := pkg.MemberSite{Path: f.Path, Name: "x", StartByte: 7, EndByte: 8, ReceiverStartByte: 5, ReceiverEndByte: 6}
	query := extension.MemberQuery{Sites: []pkg.MemberSite{blocked, pending}, Sources: []string{f.Path}}
	lowering := memberLowering{batch: &tsprogram.Batch{Projections: map[pkg.MemberSite][]tsprogram.Projection{blocked: nil}}}
	if err := lowering.apply(t.Context(), g, query, nil); err != nil {
		t.Fatal(err)
	}
	if query.Sites[0] != blocked {
		t.Fatal("lowering reordered the caller's request")
	}
	at := ir.SourceLocation{Path: f.Path, Span: ir.Span{Start: 2, End: 3}}
	if sel := g.Selections[at]; len(g.Selections) != 1 || !sel.Known || sel.HasResult() {
		t.Fatalf("expected only the blocked selection, got %+v", g.Selections)
	}
}
