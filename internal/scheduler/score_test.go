package scheduler

import (
	"slices"
	"testing"
)

// +case=Revisiting an import cannot inflate its score. Compiler feedback
// applies only to the matching site and expires on the next solve.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestRankByCurrentEvidence(t *testing.T) {
	q := newQueue([]string{"entry", "other"}, func(string) bool { return true })
	q.reserve(1)
	a := Proposal{Path: "a", Import: Site{Path: "entry", Start: 1}}
	q.Propose(a)
	q.Propose(a)
	q.Propose(Proposal{Path: "b", Import: Site{Path: "entry", Start: 2}, Local: true})
	q.Propose(Proposal{Path: "z", Import: Site{Path: "entry", Start: 3}})
	q.scoreImports(ImportGaps{Modules: func(yield func(string, int) bool) {
		if yield("entry", 3) {
			yield("other", 1)
		}
	}})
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
		q.Propose(Proposal{Path: path, Import: Site{Path: "main", Start: 1}})
	}
	q.Propose(Proposal{Path: "b", Import: Site{Path: "main", Start: 2}, Local: true})
	q.Propose(Proposal{Path: "a", Import: Site{Path: "other", Start: 1}})
	q.scoreImports(ImportGaps{Modules: func(yield func(string, int) bool) {
		for _, offset := range []int{1, 1, 2, 3} {
			if !yield("main", offset) {
				return
			}
		}
	}})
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
	q.Propose(Proposal{Path: "z", Dependent: true})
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
	site := Site{Path: "root", Start: 10}
	q.Propose(Proposal{Path: "local", Import: Site{Path: "root", Start: 5}, Local: true})
	q.Propose(Proposal{Path: "config", Manifest: true})
	q.Propose(Proposal{Path: "z.ts", Import: site})
	q.Propose(Proposal{Path: "z.js", Import: site})
	gaps := ImportGaps{
		Modules: func(yield func(string, int) bool) {
			for _, start := range []int{10, 10, 5} {
				if !yield("root", start) {
					return
				}
			}
		},
		Callees: func(yield func(string, int) bool) { yield(site.Path, site.Start) },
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
	site := Site{Path: "main.go", Start: 10}
	q.scoreImports(ImportGaps{Callees: func(yield func(string, int) bool) { yield(site.Path, site.Start) }})
	q.commit()
	q.reserve(2)
	q.Propose(Proposal{Path: "init.go", Import: Site{Path: "main.go", Start: 5}})
	q.Propose(Proposal{Path: "store.go", Import: site})
	if got := q.reserve(2); !slices.Equal(got, []string{"store.go"}) {
		t.Fatal(got)
	}
}
