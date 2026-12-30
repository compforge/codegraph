package scheduler

import (
	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// Action is the next operation for the engine. Only Compile publishes a graph.
type Action uint8

const (
	Compile Action = iota
	Scan
	Complete
	Exhausted
)

// Schedule owns discovery policy, candidate order and the publication boundary
// for one request. The engine supplies validated paths and executes each action.
type Schedule struct {
	*queue
	goal                analysis.Goal
	size, remaining     int
	published, scanning bool
}

func New(req analysis.Request, paths []string, allowed func(string) bool, limit int) *Schedule {
	s := &Schedule{goal: req.Goal, size: min(limit, max(1, req.InitialBatchSize)), remaining: limit}
	if len(req.Roots) == 1 && req.Roots[0].IsAll() {
		s.queue = allDocuments(paths)
	} else {
		s.queue = newQueue(paths, allowed)
	}
	s.scanning = req.Goal.Kind() == analysis.CallersGoal
	return s
}

func (s *Schedule) Goal() analysis.Goal   { return s.goal }
func (s *Schedule) DiscoverImports() bool { return s.goal.Kind() != analysis.GraphGoal }
func (s *Schedule) NeedsIndex() bool      { return s.scanning }
func (s *Schedule) MultipleBatches() bool {
	return s.DiscoverImports() || s.size < min(s.Len(), s.remaining)
}

// +spec=Empty scopes publish once. An empty queue alone cannot establish
// coverage while a reverse search can still discover candidates.
// +link=component://docs/engine.md#按分析请求调度文档
func (s *Schedule) Next() Action {
	switch {
	case !s.published:
		return Compile
	case s.scanning:
		return Scan
	case s.Len() == 0:
		return Complete
	case s.remaining == 0:
		return Exhausted
	default:
		return Compile
	}
}

// Wave reserves more documents within the current batch, including newly
// discovered imports. The queue retains them until Commit.
func (s *Schedule) Wave() []string { return s.reserve(s.size) }

func (s *Schedule) Commit(diagnostics []pkg.Diagnostic) {
	n := s.commit(diagnostics)
	s.published = true
	s.remaining -= n
	s.size = min(s.remaining, 2*n)
}

// FinishScan closes reverse discovery after proposing all its candidates.
func (s *Schedule) FinishScan(diagnostics []pkg.Diagnostic) {
	s.scanning = false
	s.rank(diagnostics)
}
