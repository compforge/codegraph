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
	scanTarget          int
}

// Input transfers validated document paths to the scheduler. The engine
// resolves component and symbol roots and supplies Documents only for
// exhaustive coverage. Other goals consult Allowed for new proposals.
type Input struct {
	Goal             analysis.Goal
	Roots            []string
	Documents        []string
	Allowed          func(string) bool
	InitialBatchSize int
	MaxDocuments     int
}

func New(input Input) *Schedule {
	s := &Schedule{
		goal:      input.Goal,
		size:      min(input.MaxDocuments, max(1, input.InitialBatchSize)),
		remaining: input.MaxDocuments,
		scanning:  input.Goal == analysis.Callers,
	}
	if input.Goal == analysis.AllDocuments {
		s.queue = allDocuments(input.Documents, input.Roots)
	} else {
		s.queue = newQueue(input.Roots, input.Allowed)
	}
	return s
}

func (s *Schedule) DiscoverImports() bool {
	return s.goal == analysis.Dependencies || s.goal == analysis.Callees || s.goal == analysis.Callers
}
func (s *Schedule) NeedsIndex() bool { return s.scanning }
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
	case s.scanning && s.Len() < s.scanTarget:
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
	s.remaining -= n
	s.size = min(s.remaining, 2*n)
	// +spec=Only a fixed workset can fold a small final batch into the
	// next publication. Keep the first publication and the document cap.
	// +link=component://docs/resource.md#文档顺序与资源开销
	if !s.DiscoverImports() && s.Len() <= s.remaining {
		if tail := s.Len() - s.size; tail > 0 && tail <= s.size/4 {
			s.size = s.Len()
		}
	}
	// Yield on the first reverse candidate, even if the initial publication
	// also proposed forward imports. Later scans fill a geometric batch.
	if !s.published {
		s.scanTarget = s.Len() + 1
	} else {
		s.scanTarget = max(1, s.size)
	}
	s.published = true
}

// Scanned ranks the current candidates. Only an exhaustive pass closes
// discovery. A partial pass can yield a batch while retaining the scan.
func (s *Schedule) Scanned(complete bool, diagnostics []pkg.Diagnostic) {
	s.scanning = !complete
	s.rank(diagnostics)
}

// Selected includes explicit roots and candidates waiting for compilation.
func (s *Schedule) Selected(path string) bool {
	_, ok := s.candidates[path]
	return ok
}
