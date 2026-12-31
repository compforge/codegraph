package selection

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg"
)

// +case:id=admission_bridges,desc=`Select dependency corridors between distinct code entities`,forbid=`Structural-only and dangling expansion or invented edges`
func TestAdmissionDependencyBridges(t *testing.T) {
	nodes := map[string]pkg.Node{}
	for _, id := range []string{"a", "b", "c"} {
		nodes[id] = pkg.Node{ID: id, Kind: pkg.Function}
	}
	for _, id := range []string{"local", "next", "unused", "self", "tail"} {
		nodes[id] = pkg.Node{ID: id, Kind: pkg.Variable}
	}
	nodes["field"] = pkg.Node{ID: "field", Kind: pkg.Field}
	nodes["doc"] = pkg.Node{ID: "doc", Kind: pkg.DocumentNodeKind}
	nodes["ref"] = pkg.Node{ID: "ref", Kind: pkg.ReadSite}
	selected := map[string]pkg.Node{"a": nodes["a"], "b": nodes["b"], "c": nodes["c"], "doc": nodes["doc"]}
	local := map[string]bool{"local": true, "next": true, "unused": true, "self": true, "tail": true}
	relations := map[string]pkg.Relation{}
	add := func(source, target string, kind pkg.RelationKind) {
		id := source + "/" + target
		relations[id] = pkg.Relation{ID: id, Source: source, Target: target, Kind: kind, Confidence: pkg.Speculative, Evidence: []pkg.Evidence{{Basis: "original", Confidence: pkg.Speculative}}}
	}
	add("a", "local", pkg.Encloses)
	add("local", "next", pkg.Reads)
	add("next", "local", pkg.Reads) // Cycles terminate.
	add("next", "b", pkg.Calls)
	add("a", "unused", pkg.Encloses)
	add("unused", "tail", pkg.Reads) // No core destination.
	add("doc", "tail", pkg.Declares) // Context cannot seed a bridge.
	add("a", "self", pkg.Encloses)
	add("self", "a", pkg.Reads) // Same core at both ends is insufficient.
	add("a", "field", pkg.Reads)
	add("field", "c", pkg.Reads)
	add("a", "ref", pkg.Reads)
	add("ref", "b", pkg.Reads) // Use-site occurrences are not candidates.
	original := make(map[string]pkg.Relation)
	for id, r := range relations {
		original[id] = r
	}
	if err := selectDependencyBridges(context.Background(), nodes, relations, selected, local); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"local", "next", "field"} {
		if _, ok := selected[id]; !ok {
			t.Fatal("missing bridge", id)
		}
	}
	for _, id := range []string{"unused", "self", "tail", "ref"} {
		if _, ok := selected[id]; ok {
			t.Fatal("unwanted bridge", id)
		}
	}
	if !reflect.DeepEqual(original, relations) {
		t.Fatal("projection changed original relations")
	}
}

func selectDependencyBridges(ctx context.Context, nodes map[string]pkg.Node, relations map[string]pkg.Relation, selected map[string]pkg.Node, local map[string]bool) error {
	index := ir.NewIndex(nil)
	core := selection{}
	for id, n := range nodes {
		ref := ir.SyntheticRef(id)
		index.RegisterNode(ir.Node{Node: ref.Node(), NodeKind: n.Kind, Local: local[id]})
		if _, ok := selected[id]; ok {
			core[ref] = coreSelection
		}
	}
	for _, e := range relations {
		index.AddEvidence(ir.EdgeKey{Source: ir.SyntheticRef(e.Source), Target: ir.SyntheticRef(e.Target), Kind: e.Kind}, ir.Evidence{})
	}
	// The backend reads the completed edge table.
	emit, err := (&ir.Result{Index: index}).EmitIndex(ctx)
	if err != nil {
		return err
	}
	selector := entitySelector{index: emit, selected: core, limit: 100000}
	if err := selector.bridges(ctx); err != nil {
		return err
	}
	for id, n := range nodes {
		if _, ok := selector.selected[ir.SyntheticRef(id)]; ok {
			selected[id] = n
		}
	}
	return nil
}

// +case=Distinct anchors can occur on either side of a bridge. Parallel
// sites consume traversal steps but cannot count as distinct anchors.
// +link=component://docs/admission.md#dependency-bridge-规则
func TestBridgeAnchorLabels(t *testing.T) {
	x := ir.NewIndex(nil)
	ref := ir.SyntheticRef
	for _, name := range []string{"a", "b", "in", "out", "self"} {
		local := name != "a" && name != "b"
		kind := pkg.Function
		if local {
			kind = pkg.Variable
		}
		x.Nodes[ref(name)] = ir.Node{Node: ref(name).Node(), NodeKind: kind, Local: local}
	}
	for i, pair := range [][2]string{
		{"a", "in"}, {"a", "in"}, {"b", "in"}, {"in", "a"},
		{"a", "out"}, {"out", "a"}, {"out", "b"},
		{"a", "self"}, {"a", "self"}, {"self", "a"},
	} {
		x.AddEvidence(ir.EdgeKey{Source: ref(pair[0]), Target: ref(pair[1]), Kind: pkg.Reads, Span: ir.Span{Start: i, End: i + 1}}, ir.Evidence{})
	}
	view, err := (&ir.Result{Index: x}).EmitIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	policy := Policy{NodeKinds: []pkg.NodeKind{pkg.Function}, IncludeDependencyBridges: true}
	// Five entities, two scans of ten edges and fifteen steps in each direction.
	plan := New(view, policy, 55)
	if err := plan.Analyze(t.Context()); err != nil {
		t.Fatal(err)
	}
	if plan.selected[ref("in")] != bridgeSelection || plan.selected[ref("out")] != bridgeSelection ||
		plan.Report.Bridges != 2 || plan.Report.Steps != 55 {
		t.Fatal(plan.selected, plan.Report)
	}
}

// +case=Initializer attribution changes only the projected source. Each edge
// still identifies the original call and its evidence in the emission table.
// +link=component://docs/admission.md#局部绑定与依赖归属
func TestProjectedInitializerCalls(t *testing.T) {
	owner, local, target := ir.SyntheticRef("caller"), ir.SyntheticRef("temporary"), ir.SyntheticRef("callee")
	x := ir.NewIndex(nil)
	x.Edges = []ir.Edge{
		{Edge: owner.To(local), RelationKind: pkg.Encloses},
		{Edge: local.To(target), RelationKind: pkg.Calls, SourceLocation: ir.SourceLocation{Span: ir.Span{Start: 2, End: 5}}, Evidence: []ir.Evidence{{Basis: "first"}}},
		{Edge: local.To(target), RelationKind: pkg.Calls, SourceLocation: ir.SourceLocation{Span: ir.Span{Start: 8, End: 11}}, Evidence: []ir.Evidence{{Basis: "second"}}},
	}
	view, err := (&ir.Result{Index: x}).EmitIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	selector := entitySelector{index: view, owners: dependencyOwners{local: owner}, limit: 3}
	nodes := map[ir.Ref]bridgeNode{owner: {role: anchor, id: 0}, target: {role: anchor, id: 1}}
	edges, err := selector.projectEdges(t.Context(), nodes, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 2 {
		t.Fatal(edges)
	}
	for i, edge := range edges {
		original := view.Edge(edge.EdgeID)
		if edge.From != 0 || edge.To != 1 || edge.EdgeID != i+1 || original.Source != local || original.Target != target ||
			original.Span != x.Edges[i+1].Span || !reflect.DeepEqual(slices.Collect(original.Evidence()), x.Edges[i+1].Evidence) {
			t.Fatal(edge, original)
		}
	}
}
