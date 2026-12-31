package scheduler

import (
	"cmp"
	"iter"
	"slices"
)

// Site identifies one import occurrence across discovery and compilation.
type Site struct {
	Path  string
	Start int
}

// Feedback describes one successful compilation. CalleeImports is the
// subset of missing module sites used by direct calls in the query root.
type Feedback struct {
	MissingModules iter.Seq2[string, int]
	CalleeImports  map[Site]bool
}

type candidate struct {
	imports                    map[Site]struct{}
	missingVotes               int // Extra votes at the last successful publication.
	manifest, local, dependent bool
	score                      int
}

// Reverse scans can rerank even a lone candidate. Index only outstanding
// proposals and consume each matching site once, including package fan-out.
// +link=component://docs/engine.md#根据导入事实调度
func (q *queue) scoreImports(feedback Feedback) {
	bySite := make(map[Site][]*candidate)
	for _, name := range q.pending[q.roots:] {
		c := q.candidates[name]
		c.missingVotes = 0
		if feedback.MissingModules == nil {
			continue
		}
		for site := range c.imports {
			bySite[site] = append(bySite[site], c)
		}
	}
	if len(bySite) == 0 {
		return
	}
	for path, start := range feedback.MissingModules {
		site := Site{Path: path, Start: start}
		votes := 1
		if feedback.CalleeImports[site] {
			votes++
		}
		for _, c := range bySite[site] {
			c.missingVotes += votes
		}
		delete(bySite, site)
		if len(bySite) == 0 {
			break
		}
	}
}

// rank refreshes priorities after publication or reverse discovery.
// +spec=Only the unreserved dependency suffix may be reordered. A score
// changes latency, never membership or the completion condition.
// +link=component://docs/engine.md#根据导入事实调度
func (q *queue) rank() {
	names := q.pending[max(q.roots, q.staged):]
	if len(names) < 2 {
		return
	}
	for _, name := range names {
		c := q.candidates[name]
		c.score = c.priority()
	}
	slices.SortFunc(names, func(a, b string) int {
		x, y := q.candidates[a], q.candidates[b]
		if x.manifest != y.manifest {
			if x.manifest {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(y.score, x.score), cmp.Compare(a, b))
	})
}

func (c *candidate) priority() int {
	// Each distinct site contributes once, with an extra vote for a
	// missing module and one more for a missing direct callee.
	votes := len(c.imports) + c.missingVotes
	if c.dependent {
		votes++
	}
	score := 2 * votes
	if c.local {
		score++
	}
	return score
}
