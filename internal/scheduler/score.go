package scheduler

import (
	"cmp"
	"slices"
)

// Site identifies one import occurrence across discovery and compilation.
type Site struct {
	Path  string
	Start int
}

// MissingImports is borrowed during Commit. Only matching candidate sites
// can affect order. Feedback cannot introduce new paths.
type MissingImports map[Site]bool

type candidate struct {
	imports                    map[Site]bool // true when missing at the latest commit
	manifest, local, dependent bool
	score                      int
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
	votes := len(c.imports)
	if c.dependent {
		votes++
	}
	for _, missing := range c.imports {
		if missing {
			votes++
		}
	}
	score := 2 * votes
	if c.local {
		score++
	}
	return score
}
