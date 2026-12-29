package selection

import (
	"context"
	"reflect"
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
		index.RegisterEntities(ir.Organization{Entities: []ir.Entity{{Ref: ref, Kind: n.Kind, Local: local[id]}}})
		if _, ok := selected[id]; ok {
			core[ref] = coreSelection
		}
	}
	for _, e := range relations {
		index.Add(ir.Edge{Source: ir.SyntheticRef(e.Source), Target: ir.SyntheticRef(e.Target), Kind: e.Kind})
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
