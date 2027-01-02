package scheduler

import (
	"github.com/compforge/codegraph/internal/ir"
	"github.com/compforge/codegraph/pkg/analysis"
)

// Schedule selects documents for one goal. Selected paths stay pending
// until the engine confirms publication.
type Schedule struct {
	*queue
	goal analysis.Goal
}

// Input transfers validated document paths to the scheduler. The engine
// resolves component and symbol roots and supplies Documents only for
// exhaustive coverage. Other goals consult Allowed for new proposals.
type Input struct {
	Goal      analysis.Goal
	Roots     []string
	Documents []string
	Allowed   func(string) bool
}

func New(input Input) *Schedule {
	s := &Schedule{goal: input.Goal}
	if input.Goal == analysis.All {
		s.queue = newExhaustiveQueue(input.Documents, input.Roots)
	} else {
		s.queue = newQueue(input.Roots, input.Allowed)
	}
	return s
}

func (s *Schedule) Goal() analysis.Goal { return s.goal }

func (s *Schedule) DiscoverImports() bool {
	return s.goal == analysis.Dependencies || s.goal == analysis.Callees || s.goal == analysis.Callers
}

func (s *Schedule) PrioritizeCallees() bool { return s.goal == analysis.Callees }

func (s *Schedule) NeedsIndex() bool { return s.goal == analysis.Callers }

// Next reserves up to limit additional paths. The returned slice is
// borrowed until the next operation. An empty selection is temporary
// while discovery can still propose more documents.
// +link=component://docs/scheduler.md#按分析请求调度文档
func (s *Schedule) Next(limit int) []string {
	if limit <= 0 {
		return nil
	}
	return s.reserve(s.staged + min(limit, s.Len()-s.staged))
}

// Observe borrows graph queries only for the duration of this call.
// A later selection can use their evidence before the batch is published.
func (s *Schedule) Observe(gaps ImportGaps) { s.scoreImports(gaps) }

// Commit confirms the reserved paths after publication.
func (s *Schedule) Commit() int { return s.commit() }

// Scanned ranks reverse search proposals using the last committed feedback.
func (s *Schedule) Scanned() { s.rank() }

// Selected includes explicit roots and candidates waiting for compilation.
func (s *Schedule) Selected(path string) bool {
	_, ok := s.candidates[path]
	return ok
}

// CompetingImports reports whether different import sites compete for
// the available slots. One package may propose many files for a single
// site. Manifests and known callees need no further evidence.
// +link=component://docs/scheduler.md#按声明查找直接调用
func (s *Schedule) CompetingImports(slots int) bool {
	if slots <= 0 || s.Len()-s.staged <= slots {
		return false
	}
	slots -= max(0, s.roots-s.staged)
	var first ir.ImportID
	distinct := false
	for _, path := range s.pending[max(s.roots, s.staged):] {
		c := s.candidates[path]
		known := c.manifest
		for site := range c.imports {
			known = known || s.callImports[site]
			if first.Path == "" {
				first = site
			} else if first != site {
				distinct = true
			}
		}
		if known {
			slots--
		}
		if slots <= 0 {
			return false
		}
	}
	return distinct
}
