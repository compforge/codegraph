package ir

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/graph"
)

// +case=A physical path survives staging and compilation without entering
// the source edge table or imposing a semantic completeness rule.
// +link=component://docs/ir/README.md#物理归属
func TestPhysicalParents(t *testing.T) {
	g := NewSources(AnalysisScope{})
	f := Facts{Path: "a/b/run.go", Declarations: []Declaration{{Name: "Run", Kind: "function", Parent: -1}}}
	g.AddDocument(f)
	g.AddDocument(f)
	g.AddDocument(Facts{Path: "a/readme"})
	if len(g.Index.Nodes) != 5 || !slices.Equal(slices.Collect(g.Scope.DocumentsIn("a")), []string{"a/readme"}) {
		t.Fatal("expected three directories and two documents")
	}
	stage := g.StageSources()
	stage.AddDocument(Facts{Path: "a/b/more.go"})
	if got := slices.Collect(g.Scope.DocumentsIn("a/b")); !slices.Equal(got, []string{f.Path}) {
		t.Fatal("staged document leaked", got)
	}
	if err := g.Index.DeclareSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	v, err := g.EmitIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	chain := []Ref{DeclarationRef(f.Path, 0), DocumentRef(f.Path), DirectoryRef("a/b"), DirectoryRef("a"), DirectoryRef(".")}
	for i, ref := range chain {
		n := g.Index.Nodes[ref]
		if n.Gaps(graph.GapContext{Through: graph.O2}) != nil {
			t.Fatal("unexpected completeness rule", ref)
		}
		var parents []Ref
		for edge := range v.Outgoing(ref) {
			if edge.Kind == pkg.LocatedIn {
				parents = append(parents, edge.Target)
			}
		}
		if i == len(chain)-1 {
			if len(parents) != 0 {
				t.Fatal("root has a parent", parents)
			}
			break
		}
		parent := chain[i+1]
		if !slices.Equal(parents, []Ref{parent}) {
			t.Fatalf("parents(%v)=%v", ref, parents)
		}
		count := 0
		for edge := range v.Incoming(parent) {
			if edge.Kind == pkg.LocatedIn && edge.Source == ref {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("expected one incoming physical edge from %v, got %d", ref, count)
		}
	}
	if v.EdgeCount() != 2 || v.Edge(0).Kind != pkg.Declares || v.Edge(1).Kind != pkg.Encloses {
		t.Fatal("physical structure changed source edge ordinals")
	}
}

func TestDirectoryArtifact(t *testing.T) {
	d := graphRecord{Files: []fileRecord{{Path: "src/a"}}}
	for _, n := range NewSources(NewAnalysisScope(map[string]Facts{"src/a": {Path: "src/a"}})).Index.Nodes {
		d.Nodes = append(d.Nodes, n)
	}
	if _, err := d.restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	d.Nodes = append(d.Nodes, Node{Node: DirectoryRef("orphan").Node(), NodeKind: pkg.DirectoryNodeKind, Name: "orphan"})
	if _, err := d.restore(t.Context()); err == nil {
		t.Fatal("accepted a directory without an admitted descendant")
	}
	d.Nodes = slices.DeleteFunc(d.Nodes, func(n Node) bool { return n.Ref.IsDirectory() })
	if _, err := d.restore(t.Context()); err == nil {
		t.Fatal("accepted a document without its ancestors")
	}
}
