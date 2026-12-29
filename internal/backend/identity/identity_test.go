package identity

import (
	"strings"
	"testing"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/identity"
)

// +case=Physical and aggregate edges have different domains even when the
// endpoints match. Multiple uses and declarations keep their own IDs.
// +link=component://docs/resource.md#结构化身份与图-id
func TestGraphIdentities(t *testing.T) {
	if DocumentKey("a").ID() != "document:a" || DirectoryKey(".").ID() != "directory:." {
		t.Fatal("paths must stay readable")
	}
	keys := []identity.Identity{
		DocumentKey("a"), DirectoryKey("a"), SyntheticKey("a"),
		DeclarationKey{"a", pkg.Function, "run", 1}, DeclarationKey{"a", pkg.Function, "run", 2},
		OccurrenceKey{"a", pkg.ReadSite, pkg.Reads, 1, 2, "x", "obj"},
		OccurrenceKey{"a", pkg.ReadSite, pkg.Reads, 1, 2, "x", "other"},
		OccurrenceKey{"a", pkg.ReadSite, pkg.Writes, 1, 2, "x", "obj"},
		RelationKey{"a", "b", pkg.Calls, "app", 1, 2},
		RelationKey{"a", "b", pkg.Calls, "app", 1, 3},
		RelationKey{"b", "a", pkg.Calls, "app", 1, 2},
		ContainmentKey{"a", "b"}, DependencyKey{"a", "b"}, DependencyKey{"b", "a"},
	}
	seen := make(map[string]bool)
	for _, k := range keys {
		id := k.ID()
		if id == "" || seen[id] || id != k.ID() {
			t.Fatalf("invalid identity %q for %#v", id, k)
		}
		seen[id] = true
	}
	if (ContainmentKey{"a", "b"}).ID() == strings.TrimPrefix((DependencyKey{"a", "b"}).ID(), "dependency:") {
		t.Fatal("two edge domains use the same digest")
	}
}

func BenchmarkRelationID(b *testing.B) {
	key := RelationKey{
		Source: "node:" + strings.Repeat("a", 64), Target: "node:" + strings.Repeat("b", 64),
		Kind: pkg.Calls, Path: "src/app.ts", Start: 128, End: 144,
	}
	b.ReportAllocs()
	for b.Loop() {
		key.ID()
	}
}
