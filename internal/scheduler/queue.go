// Package scheduler selects the next documents for one analysis request.
// It borrows paths and source locations, never source files or a compiler graph.
package scheduler

import (
	"cmp"
	"slices"

	"github.com/compforge/codegraph/pkg"
	"github.com/compforge/codegraph/pkg/analysis"
)

// queue keeps staged documents pending until their batch is published.
// Only candidates after the staged prefix and explicit roots may move.
type queue struct {
	pending       []string
	roots, staged int
	allowed       func(string) bool
	// A nil entry reserves a root or a path already selected for reading.
	candidates map[string]*candidate
}

// allDocuments takes ownership of unique, in-scope catalog paths. Exhaustive
// requests need no candidate index.
func allDocuments(paths []string, roots []analysis.Root) *queue {
	if len(roots) == 0 {
		slices.Sort(paths)
	} else {
		// Store priorities only for explicit roots. Unranked paths follow
		// all roots in snapshot-relative order.
		rank := make(map[string]int, len(roots))
		for i, root := range roots {
			if _, ok := rank[root.Path()]; !ok {
				rank[root.Path()] = i - len(roots)
			}
		}
		slices.SortFunc(paths, func(a, b string) int {
			return cmp.Or(cmp.Compare(rank[a], rank[b]), cmp.Compare(a, b))
		})
	}
	return &queue{pending: paths, roots: len(paths)}
}

// newQueue takes ownership of validated roots, preserving first occurrence
// order. The scope predicate applies to all later proposals.
func newQueue(roots []string, allowed func(string) bool) *queue {
	q := &queue{pending: roots[:0], allowed: allowed, candidates: make(map[string]*candidate, len(roots))}
	for _, name := range roots {
		if _, known := q.candidates[name]; !known {
			q.pending = append(q.pending, name)
			q.candidates[name] = nil
		}
	}
	q.roots = len(q.pending)
	return q
}

// Len includes the current uncommitted batch.
func (q *queue) Len() int { return len(q.pending) }

// Pending returns a snapshot in scheduling order.
func (q *queue) Pending() []string { return slices.Clone(q.pending) }

// reserve reserves a wave within the batch limit, including earlier waves.
// The returned slice is borrowed until the next queue operation.
func (q *queue) reserve(limit int) []string {
	end := min(len(q.pending), limit)
	if q.staged > 0 && end > q.staged {
		// The previous wave exhausted all known work. These candidates
		// have not been through a compiler pass yet.
		q.rank(nil)
	}
	names := q.pending[q.staged:end:end]
	if q.candidates != nil {
		for _, name := range names {
			q.candidates[name] = nil
		}
	}
	q.staged = end
	return names
}

// Proposal records evidence for one path. An empty Import denotes a
// prerequisite or sibling without its own import occurrence.
type Proposal struct {
	Path            string
	Manifest, Local bool
	Dependent       bool // Reached by following reverse imports or package membership.
	Import          Site
}

// +spec=Reject out-of-scope and selected paths before scoring. Repeated
// proposals add evidence to the same queued document.
// +link=component://docs/engine.md#根据导入事实调度
func (q *queue) Propose(p Proposal) {
	c, known := q.candidates[p.Path]
	if !known {
		if q.allowed == nil || !q.allowed(p.Path) {
			return
		}
		c = &candidate{}
		q.candidates[p.Path] = c
		q.pending = append(q.pending, p.Path)
	}
	if c == nil {
		return
	}
	c.manifest = c.manifest || p.Manifest
	c.local = c.local || p.Local
	c.dependent = c.dependent || p.Dependent
	if p.Import.Path != "" {
		if c.imports == nil {
			c.imports = make(map[Site]bool)
		}
		c.imports[p.Import] = true
	}
}

// commit advances coverage after a successful publication and returns
// the number of newly published paths.
func (q *queue) commit(diagnostics []pkg.Diagnostic) int {
	n := q.staged
	q.pending = q.pending[n:]
	q.roots = max(0, q.roots-n)
	q.staged = 0
	q.rank(diagnostics)
	return n
}
