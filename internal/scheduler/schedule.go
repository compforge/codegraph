package scheduler

import "github.com/compforge/codegraph/pkg/analysis"

// Schedule selects documents for one goal. Selected paths stay pending
// until the engine confirms them together with the latest feedback.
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

func (s *Schedule) DiscoverImports() bool {
	return s.goal == analysis.Dependencies || s.goal == analysis.Callees || s.goal == analysis.Callers
}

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

// Commit applies fresh feedback to unselected candidates and returns
// the number of paths confirmed since the previous commit.
func (s *Schedule) Commit(feedback Feedback) int { return s.commit(feedback) }

// Scanned ranks reverse search proposals using the last committed feedback.
func (s *Schedule) Scanned() { s.rank() }

// Selected includes explicit roots and candidates waiting for compilation.
func (s *Schedule) Selected(path string) bool {
	_, ok := s.candidates[path]
	return ok
}
