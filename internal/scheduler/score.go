package scheduler

import (
	"cmp"
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// Site identifies one import occurrence across discovery and compilation.
type Site struct {
	Path  string
	Start int
}

type candidate struct {
	imports                    map[Site]bool
	manifest, local, dependent bool
	score                      int
}

// Rank refreshes priorities after publication or reverse discovery.
// +spec=Only the unreserved dependency suffix may be reordered. A score
// changes latency, never membership or the completion condition.
// +link=component://docs/engine.md#根据导入事实调度
func (q *Queue) Rank(diagnostics []pkg.Diagnostic) {
	names := q.pending[max(q.roots, q.staged):]
	if len(names) < 2 {
		return
	}
	gaps := make(map[Site]bool)
	for _, d := range diagnostics {
		if d.Code == "unresolved_import" {
			gaps[Site{d.Location.Path, d.Location.StartByte}] = true
		}
	}
	for _, name := range names {
		c := q.candidates[name]
		c.score = c.priority(gaps)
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

func (c *candidate) priority(gaps map[Site]bool) int {
	// Each distinct site contributes once, with an extra vote for a
	// compiler-confirmed gap. Locality breaks ties between equal totals.
	votes := len(c.imports)
	if c.dependent {
		votes++
	}
	for site := range c.imports {
		if gaps[site] {
			votes++
		}
	}
	score := 2 * votes
	if c.local {
		score++
	}
	return score
}
