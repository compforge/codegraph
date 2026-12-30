package scheduler

import (
	"iter"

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
	goal                    analysis.Goal
	size, remaining, growth int
	published, scanning     bool
	scanTarget              int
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
		growth:    2,
		size:      min(input.MaxDocuments, max(1, input.InitialBatchSize)),
		remaining: input.MaxDocuments,
		scanning:  input.Goal == analysis.Callers,
	}
	if input.Goal == analysis.All {
		s.queue = newExhaustiveQueue(input.Documents, input.Roots)
		// Compare only complete schedules. Retain the intermediate
		// publication on small scopes and prefer more frequent updates on ties.
		if total := s.Len(); total <= s.remaining {
			if fourfold := intermediateWork(total, s.size, 4); fourfold > 0 && fourfold < intermediateWork(total, s.size, 2) {
				s.growth = 4
			}
		}
	} else {
		s.queue = newQueue(input.Roots, input.Allowed)
	}
	return s
}

// +spec=Each publication solves the cumulative prefix. The first and
// last cost the same under either growth factor, so count only the
// documents submitted to intermediate solves. No paths are read here.
// +link=component://docs/resource.md#文档顺序与资源开销
func intermediateWork(total, first, growth int) int {
	work := 0
	for covered, batch := first, first; covered < total; {
		batch = fixedBatchSize(total-covered, growth*batch)
		covered += batch
		if covered < total {
			work += covered
		}
	}
	return work
}

// Fold a tail of at most one quarter of the next batch. Use the same
// boundary when estimating work and when committing a publication.
func fixedBatchSize(pending, size int) int {
	if pending-size <= size/4 {
		return pending
	}
	return size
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

// FinalBatch is checked after the last wave and its import proposals.
// A reverse scan can still add work. Reaching the document cap ends
// compilation without claiming that every pending path was covered.
// +link=component://docs/resource.md#文档顺序与资源开销
func (s *Schedule) FinalBatch() bool {
	return !s.scanning && (s.staged == s.Len() || s.staged == s.remaining)
}

// Commit borrows the semantic result's missing module sites during ranking.
// Only pending proposals can gain priority. No site can add a document.
func (s *Schedule) Commit(missing iter.Seq2[string, int]) {
	n := s.commit(missing)
	s.remaining -= n
	s.size = min(s.remaining, s.growth*n)
	// +spec=Only a fixed workset can fold a small final batch into the
	// next publication. Keep the first publication and the document cap.
	// +link=component://docs/resource.md#文档顺序与资源开销
	if !s.DiscoverImports() && s.Len() <= s.remaining {
		s.size = fixedBatchSize(s.Len(), s.size)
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
func (s *Schedule) Scanned(complete bool) {
	s.scanning = !complete
	s.rank()
}

// Selected includes explicit roots and candidates waiting for compilation.
func (s *Schedule) Selected(path string) bool {
	_, ok := s.candidates[path]
	return ok
}
