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

type candidate struct {
	imports                    map[Site]struct{}
	missingVotes               int // Extra votes at the last successful publication.
	manifest, local, dependent bool
	score                      int
}

// Reverse scans can rerank even a lone candidate. Index only outstanding
// proposals and consume each matching site once, including package fan-out.
// +link=component://docs/engine.md#根据导入事实调度
func (q *queue) scoreImports(missing iter.Seq2[string, int]) {
	bySite := make(map[Site][]*candidate)
	for _, name := range q.pending[q.roots:] {
		c := q.candidates[name]
		c.missingVotes = 0
		if missing == nil {
			continue
		}
		for site := range c.imports {
			bySite[site] = append(bySite[site], c)
		}
	}
	if len(bySite) == 0 {
		return
	}
	for path, start := range missing {
		site := Site{Path: path, Start: start}
		for _, c := range bySite[site] {
			c.missingVotes++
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
	// compiler-confirmed gap. Locality breaks ties between equal totals.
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
