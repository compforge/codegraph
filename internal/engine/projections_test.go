package engine

import (
	"reflect"
	"slices"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=Repository projections need no Cypher store, even when the query row budget is smaller than the graph.
// +link=component://docs/backend/query.md
func TestNativeProjections(t *testing.T) {
	g := built(t, Options{MaxResultRows: 1})
	ids, docs, dirs := g.SymbolIDs(), g.DocumentDependencies(), g.DirectoryDependencies()
	if len(ids) < 2 || len(docs) < 2 || len(dirs) == 0 {
		t.Fatalf("symbols=%d documents=%d directories=%d", len(ids), len(docs), len(dirs))
	}
	ids[0] = "modified"
	docs[0].SourceRelationIDs[0] = "modified"
	dirs[0].SourceRelationIDs[0] = "modified"
	if g.SymbolIDs()[0] == "modified" || g.DocumentDependencies()[0].SourceRelationIDs[0] == "modified" || g.DirectoryDependencies()[0].SourceRelationIDs[0] == "modified" {
		t.Fatal("caller mutated the published graph")
	}
}

func TestNativeProjectionParity(t *testing.T) {
	for _, level := range []analysis.Level{analysis.O0, analysis.O1, analysis.O2} {
		t.Run(string(level), func(t *testing.T) {
			g := built(t, Options{Level: level})
			var ids []string
			for _, row := range query(t, g, "MATCH (s) WHERE s.level = 'symbol' RETURN s.id AS id ORDER BY s.id", nil) {
				ids = append(ids, row["id"].(string))
			}
			if !slices.Equal(ids, g.SymbolIDs()) {
				t.Fatalf("symbols %v, want %v", g.SymbolIDs(), ids)
			}
			for name, got := range map[string][]pkg.Relation{"document": g.DocumentDependencies(), "directory": g.DirectoryDependencies()} {
				var want []pkg.Relation
				for _, row := range query(t, g, "MATCH ()-[r:depends_on]->() WHERE r.level = $level RETURN r ORDER BY r.id", map[string]any{"level": name}) {
					want = append(want, row["r"].(pkg.Relation))
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s dependencies %+v, want %+v", name, got, want)
				}
			}
		})
	}
}
