package scheduler

import (
	"cmp"
	"iter"
	"math"
	"slices"

	"github.com/compforge/codegraph/internal/ir"
)

// ImportGaps is the scheduler's read-only view of the semantic graph.
// Calls selects missing module sites on call paths relevant to the goal.
type ImportGaps struct {
	Modules iter.Seq[ir.ImportID]
	Calls   iter.Seq[ir.ImportID]
}

type candidate struct {
	imports                    map[ir.ImportID]struct{}
	missingVotes               int // Extra votes from the latest solve.
	manifest, local, callMatch bool
	reverseDepth               int
	score                      int
}

func (c *candidate) caller() bool { return c.reverseDepth != 0 || c.callMatch }

func (c *candidate) hasCallImport(sites map[ir.ImportID]bool) bool {
	for site := range c.imports {
		if sites[site] {
			return true
		}
	}
	return false
}

// Reverse scans can rerank even a lone candidate. Index only outstanding
// proposals and consume each matching site once, including package fan-out.
// +link=component://docs/scheduler.md#根据导入事实调度
func (q *queue) scoreImports(gaps ImportGaps) {
	clear(q.callImports)
	if gaps.Calls != nil {
		for site := range gaps.Calls {
			if q.callImports == nil {
				q.callImports = make(map[ir.ImportID]bool)
			}
			q.callImports[site] = true
		}
	}
	bySite := make(map[ir.ImportID][]*candidate)
	for _, name := range q.pending[max(q.roots, q.staged):] {
		c := q.candidates[name]
		c.missingVotes = 0
		if gaps.Modules == nil {
			continue
		}
		for site := range c.imports {
			if q.callImports[site] {
				continue // Count both votes together when ranking.
			}
			bySite[site] = append(bySite[site], c)
		}
	}
	if len(bySite) == 0 {
		return
	}
	for site := range gaps.Modules {
		for _, c := range bySite[site] {
			c.missingVotes++
		}
		delete(bySite, site)
		if len(bySite) == 0 {
			break
		}
	}
}

// rank refreshes priorities before selection or after publication and reverse discovery.
// +spec=Only the unreserved dependency suffix may be reordered. A score
// changes latency, never membership or the completion condition.
// +link=component://docs/scheduler.md#根据导入事实调度
func (q *queue) rank() {
	names := q.pending[max(q.roots, q.staged):]
	if len(names) < 2 {
		return
	}
	for _, name := range names {
		c := q.candidates[name]
		c.score = c.priority(q.callImports)
	}
	slices.SortFunc(names, func(a, b string) int {
		x, y := q.candidates[a], q.candidates[b]
		if x.manifest != y.manifest {
			if x.manifest {
				return -1
			}
			return 1
		}
		if x.caller() != y.caller() {
			if x.caller() {
				return -1
			}
			return 1
		}
		if x.score != y.score {
			return cmp.Compare(y.score, x.score)
		}
		// A matching call is a stronger hint than a plain mention.
		// Keep aliases eligible even with no matching spelling.
		if x.callMatch != y.callMatch {
			if x.callMatch {
				return -1
			}
			return 1
		}
		dx, dy := cmp.Or(x.reverseDepth, math.MaxInt), cmp.Or(y.reverseDepth, math.MaxInt)
		return cmp.Or(cmp.Compare(dx, dy), cmp.Compare(a, b))
	})
}

func (c *candidate) priority(calls map[ir.ImportID]bool) int {
	// Each distinct site contributes once, with an extra vote for a
	// missing module and one more for a missing module on a relevant call path.
	votes := len(c.imports) + c.missingVotes
	if len(calls) != 0 {
		for site := range c.imports {
			if calls[site] {
				votes += 2
			}
		}
	}
	if c.reverseDepth != 0 {
		votes++
	}
	score := 2 * votes
	if c.local {
		score++
	}
	return score
}
