package ir

import "testing"

// +case=Reading a document pays once without publishing a node. Admission
// transfers ownership, freeing space without refunding the read budget.
// +link=component://docs/resource.md#单文档事实的存储
func TestDocumentScan(t *testing.T) {
	g := NewSources(AnalysisScope{})
	scan := NewDocumentScan(1, 3)
	g.Scan = scan
	a := Facts{Path: "a.ts", Source: []byte("one")}
	b := Facts{Path: "b.ts", Source: []byte("two")}
	for _, f := range []Facts{a, b} {
		scan.Record(f.Path, f.MaterialBytes())
		scan.Retain(f)
	}
	scan.Record(a.Path, a.MaterialBytes())
	if scan.Len() != 2 || scan.SourceBytes() != 6 || scan.Facts(a.Path) == nil || scan.Facts(b.Path) != nil {
		t.Fatalf("scan=%+v", scan)
	}
	for _, view := range []*Graph{g, g.ForkSources(), g.StageSources()} {
		if len(view.Files) != 0 || len(view.Nodes) != 0 || len(view.Scope.Names) != 0 || (view != g && view.Scan != nil) {
			t.Fatal("scan changed compiler visibility")
		}
	}
	g.AddDocument(*scan.Facts(a.Path))
	scan.Retain(b)
	if scan.Facts(a.Path) != nil || !scan.Has(a.Path) || scan.Facts(b.Path) == nil || scan.SourceBytes() != 6 {
		t.Fatal("admission lost coverage or failed to free temporary capacity")
	}
	scan.Release()
	scan.Release()
	if scan.Len() != 0 || scan.SourceBytes() != 0 || string(g.Files[a.Path].Source) != "one" || g.Nodes[DocumentRef(a.Path)].Name != "a.ts" {
		t.Fatal("scan release must preserve admitted documents")
	}
}

func TestDocumentScanByteLimit(t *testing.T) {
	s := NewDocumentScan(3, 4)
	for _, f := range []Facts{{Path: "a", Source: []byte("123")}, {Path: "b", Source: []byte("12")}, {Path: "c", Source: []byte("1")}} {
		s.Record(f.Path, f.MaterialBytes())
		s.Retain(f)
	}
	if s.Facts("a") == nil || s.Facts("b") != nil || s.Facts("c") == nil || s.SourceBytes() != 6 {
		t.Fatalf("scan=%+v", s)
	}
}
