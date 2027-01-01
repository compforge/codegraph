package engine

import "github.com/compforge/codegraph/pkg/analysis"

// batchPlan limits cumulative solves within one request. Only a successful
// publication spends its reserved document slots.
type batchPlan struct {
	size, remaining, growth int
	fixed                   bool
	reverse                 bool
}

func newBatchPlan(goal analysis.Goal, total, initial, limit int) batchPlan {
	p := batchPlan{
		size:      min(limit, max(1, initial)),
		remaining: limit,
		growth:    2,
		reverse:   goal == analysis.Callers,
		fixed:     goal == analysis.RootsOnly || goal == analysis.All,
	}
	// Compare only complete schedules. Prefer more frequent publications on ties.
	if goal == analysis.All && total <= limit {
		if fourfold := intermediateWork(total, p.size, 4); fourfold > 0 && fourfold < intermediateWork(total, p.size, 2) {
			p.growth = 4
		}
	}
	return p
}

func (p batchPlan) multiple(total int) bool {
	return !p.fixed || p.size < min(total, p.remaining)
}

// +spec=Only a fixed workset can fold a small tail into the next batch.
// Keep the first publication and the document cap.
// +link=component://docs/resource.md#文档顺序与资源开销
func (p *batchPlan) advance(added, pending int) {
	p.remaining -= added
	// A sparse reverse scan may fill only one slot. Shrinking the
	// next scan to two paths would repeatedly solve the whole prefix.
	base := added
	if p.reverse {
		base = p.size
	}
	p.size = min(p.remaining, p.growth*base)
	if p.fixed && pending <= p.remaining {
		p.size = fixedBatchSize(pending, p.size)
	}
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
