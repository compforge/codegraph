package scheduler

import (
	"slices"
	"testing"

	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/analysis"
)

// +case=The limit applies to this selection. A later selection can take
// fewer paths, including new dependencies, without committing earlier ones.
// +link=component://docs/scheduler.md#按分析请求调度文档
func TestScheduleNext(t *testing.T) {
	s := New(Input{Goal: analysis.Dependencies, Roots: []string{"main", "config"}, Allowed: func(string) bool { return true }})
	if got := s.Next(2); !slices.Equal(got, []string{"main", "config"}) {
		t.Fatal(got)
	}
	s.Propose(Proposal{Path: "lib"})
	s.Propose(Proposal{Path: "manifest", Manifest: true})
	if got := s.Next(0); len(got) != 0 {
		t.Fatalf("zero slots selected %v", got)
	}
	if got := s.Next(1); !slices.Equal(got, []string{"manifest"}) {
		t.Fatalf("second selection %v", got)
	}
	if got := s.Pending(); !slices.Equal(got, []string{"main", "config", "manifest", "lib"}) {
		t.Fatalf("lost reserved paths: %v", got)
	}
	if n := s.Commit(); n != 3 {
		t.Fatalf("committed %d paths", n)
	}
	if got := s.Next(2); !slices.Equal(got, []string{"lib"}) || len(s.Next(1)) != 0 {
		t.Fatalf("remaining paths %v", got)
	}
}

// +case=An empty selection can be followed by discoveries from a caller scan.
// +link=component://docs/scheduler.md#反向查找调用者
func TestScheduleReverseDiscovery(t *testing.T) {
	s := New(Input{Goal: analysis.Callers, Roots: []string{"api.ts"}, Allowed: func(string) bool { return true }})
	if !s.NeedsIndex() || !slices.Equal(s.Next(1), []string{"api.ts"}) {
		t.Fatal("missing declaration")
	}
	s.Commit()
	if len(s.Next(2)) != 0 {
		t.Fatal("unexpected caller before scan")
	}
	s.Propose(Proposal{Path: "run.ts"})
	s.Scanned()
	if got := s.Next(2); !slices.Equal(got, []string{"run.ts"}) {
		t.Fatalf("missing caller: %v", got)
	}
}

// +case=Compiler feedback survives reverse discovery even when a lone
// candidate needed no sorting at commit. Rediscovery cannot erase its vote.
// +link=component://docs/scheduler.md#根据导入事实调度
func TestScanUsesCommittedImportSites(t *testing.T) {
	s := New(Input{Goal: analysis.Callers, Roots: []string{"entry"}, Allowed: func(string) bool { return true }})
	s.Next(1)
	z := Proposal{Path: "z", Import: ir.ImportID{Path: "entry", Ordinal: 7}}
	s.Propose(z)
	s.Observe(ImportGaps{Modules: slices.Values([]ir.ImportID{z.Import})})
	s.Commit()
	s.Propose(z)
	s.Propose(Proposal{Path: "a", ReverseDepth: 2, Local: true})
	s.Scanned()
	if got := s.Pending(); !slices.Equal(got, []string{"z", "a"}) {
		t.Fatalf("rank after scan = %v", got)
	}
}

// +case=The same import can name several files. New evidence matters
// when a second site competes for a slot, and observing it does not commit.
// +link=component://docs/scheduler.md#按声明查找直接调用
func TestScheduleObserveBeforeCommit(t *testing.T) {
	s := New(Input{Goal: analysis.Callees, Roots: []string{"main"}, Allowed: func(string) bool { return true }})
	s.Next(1)
	for _, name := range []string{"a", "b"} {
		s.Propose(Proposal{Path: name, Import: ir.ImportID{Path: "main", Ordinal: 1}})
	}
	if s.CompetingImports(1) {
		t.Fatal("single package fan-out")
	}
	s.Propose(Proposal{Path: "z", Import: ir.ImportID{Path: "main", Ordinal: 2}})
	if !s.CompetingImports(1) || s.CompetingImports(3) {
		t.Fatal("expected competition only under the document limit")
	}
	s.Propose(Proposal{Path: "config", Manifest: true})
	if s.CompetingImports(1) || !s.CompetingImports(2) {
		t.Fatal("manifest must keep precedence")
	}
	s.Observe(ImportGaps{Callees: slices.Values([]ir.ImportID{{Path: "main", Ordinal: 2}})})
	if s.CompetingImports(2) {
		t.Fatal("known callee fills the remaining slot")
	}
	if got := s.Next(2); !slices.Equal(got, []string{"config", "z"}) {
		t.Fatalf("next=%v", got)
	}
	if got := s.Pending(); !slices.Equal(got, []string{"main", "config", "z", "a", "b"}) {
		t.Fatalf("pending=%v", got)
	}
	if n := s.Commit(); n != 3 {
		t.Fatalf("committed=%d", n)
	}
}
