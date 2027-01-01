package scheduler

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
)

// +case=Revisiting an import cannot inflate its score. Compiler feedback
// applies only to the matching site and expires on the next solve.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestRankByCurrentEvidence(t *testing.T) {
	q := newQueue([]string{"entry", "other"}, func(string) bool { return true })
	q.reserve(1)
	a := Proposal{Path: "a", Import: ir.ImportID{Path: "entry", Ordinal: 1}}
	q.Propose(a)
	q.Propose(a)
	q.Propose(Proposal{Path: "b", Import: ir.ImportID{Path: "entry", Ordinal: 2}, Local: true})
	q.Propose(Proposal{Path: "z", Import: ir.ImportID{Path: "entry", Ordinal: 3}})
	q.scoreImports(ImportGaps{Modules: slices.Values([]ir.ImportID{
		{Path: "entry", Ordinal: 3}, {Path: "other", Ordinal: 1},
	})})
	q.commit()
	if got := q.Pending(); !slices.Equal(got, []string{"other", "z", "b", "a"}) {
		t.Fatalf("with compiler gaps = %v", got)
	}
	q.reserve(1)
	q.scoreImports(ImportGaps{})
	q.commit()
	if got := q.Pending(); !slices.Equal(got, []string{"b", "a", "z"}) {
		t.Fatalf("after gaps cleared = %v", got)
	}
}

// +case=One unresolved package import promotes every matching file once.
// A later duplicate cannot outweigh a different site or add a candidate.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestMissingModuleFanout(t *testing.T) {
	q := newQueue(nil, func(string) bool { return true })
	for _, path := range []string{"x", "y"} {
		q.Propose(Proposal{Path: path, Import: ir.ImportID{Path: "main", Ordinal: 1}})
	}
	q.Propose(Proposal{Path: "b", Import: ir.ImportID{Path: "main", Ordinal: 2}, Local: true})
	q.Propose(Proposal{Path: "a", Import: ir.ImportID{Path: "other", Ordinal: 1}})
	q.scoreImports(ImportGaps{Modules: slices.Values([]ir.ImportID{
		{Path: "main", Ordinal: 1}, {Path: "main", Ordinal: 1},
		{Path: "main", Ordinal: 2}, {Path: "main", Ordinal: 3},
	})})
	q.commit()
	if got := q.Pending(); !slices.Equal(got, []string{"b", "x", "y", "a"}) {
		t.Fatalf("rank after fan-out = %v", got)
	}
}

// +case=An import chain outweighs a local name match. Duplicate paths
// still occupy just one slot behind the configuration files.
// +link=component://docs/scheduler.md#反向查找调用者
func TestRankReverseImports(t *testing.T) {
	q := newQueue(nil, func(string) bool { return true })
	q.Propose(Proposal{Path: "a", Local: true})
	q.Propose(Proposal{Path: "z"})
	q.Propose(Proposal{Path: "z", ReverseDepth: 2})
	q.Propose(Proposal{Path: "config", Manifest: true})
	q.rank()
	if got := q.Pending(); !slices.Equal(got, []string{"config", "z", "a"}) {
		t.Fatalf("candidates=%v", got)
	}
}

// +case=An unresolved direct call adds one vote per import site to every
// candidate for that site. Explicit roots and manifests keep precedence.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestCalleeImportPriority(t *testing.T) {
	q := newQueue([]string{"root", "extra"}, func(string) bool { return true })
	q.reserve(1)
	site := ir.ImportID{Path: "root", Ordinal: 10}
	q.Propose(Proposal{Path: "local", Import: ir.ImportID{Path: "root", Ordinal: 5}, Local: true})
	q.Propose(Proposal{Path: "config", Manifest: true})
	q.Propose(Proposal{Path: "z.ts", Import: site})
	q.Propose(Proposal{Path: "z.js", Import: site})
	gaps := ImportGaps{
		Modules: slices.Values([]ir.ImportID{site, site, {Path: "root", Ordinal: 5}}),
		Callees: slices.Values([]ir.ImportID{site}),
	}
	q.scoreImports(gaps)
	q.commit()
	if got := q.Pending(); !slices.Equal(got, []string{"extra", "config", "z.js", "z.ts", "local"}) {
		t.Fatal(got)
	}
	if got := q.candidates["z.ts"].score; got != 6 {
		t.Fatalf("repeated import score = %d, want 6", got)
	}
	q.reserve(1)
	gaps.Callees = nil
	q.scoreImports(gaps)
	q.commit()
	if got := q.Pending(); !slices.Equal(got, []string{"config", "local", "z.js", "z.ts"}) {
		t.Fatal(got)
	}
}

// +case=After reading the manifest a new wave can score the import, even
// though its candidates were unknown at the previous publication.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestCalleeAfterManifest(t *testing.T) {
	q := newQueue([]string{"main.go"}, func(string) bool { return true })
	q.reserve(1)
	q.Propose(Proposal{Path: "go.mod", Manifest: true})
	site := ir.ImportID{Path: "main.go", Ordinal: 10}
	q.scoreImports(ImportGaps{Callees: slices.Values([]ir.ImportID{site})})
	q.commit()
	q.reserve(2)
	q.Propose(Proposal{Path: "init.go", Import: ir.ImportID{Path: "main.go", Ordinal: 5}})
	q.Propose(Proposal{Path: "store/save.go", Import: site})
	q.Propose(Proposal{Path: "store/types.go", Import: site})
	if got := q.reserve(3); !slices.Equal(got, []string{"store/save.go", "store/types.go"}) {
		t.Fatal(got)
	}
}

// +case=Only tied candidates use call spelling and then shortest import
// distance. Later shortcuts never move a reserved path or erase a match.
// +link=component://docs/scheduler.md#反向查找调用者
func TestCallerTieBreaks(t *testing.T) {
	q := newQueue([]string{"root"}, func(string) bool { return true })
	q.Propose(Proposal{Path: "a", ReverseDepth: 3})
	q.Propose(Proposal{Path: "b", ReverseDepth: 2})
	q.Propose(Proposal{Path: "c", ReverseDepth: 4, CallMatch: true})
	q.Propose(Proposal{Path: "d", ReverseDepth: 5, Local: true})
	q.Propose(Proposal{Path: "e", CallMatch: true})
	q.Propose(Proposal{Path: "e", ReverseDepth: 5})
	q.rank()
	if got := q.Pending(); !slices.Equal(got, []string{"root", "d", "c", "e", "b", "a"}) {
		t.Fatal(got)
	}
	q.reserve(3)
	q.Propose(Proposal{Path: "e", ReverseDepth: 2})
	q.Propose(Proposal{Path: "e", ReverseDepth: 6})
	q.Propose(Proposal{Path: "a", ReverseDepth: 1, CallMatch: true})
	q.rank()
	if got := q.Pending(); !slices.Equal(got, []string{"root", "d", "c", "a", "e", "b"}) {
		t.Fatal(got)
	}
	if got := q.candidates["e"].reverseDepth; got != 2 {
		t.Fatal(got)
	}
}
