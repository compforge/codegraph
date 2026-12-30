// Package scheduler selects the next documents for one analysis request.
// It borrows paths and source locations, never source files or a compiler graph.
package scheduler

import (
	"cmp"
	"slices"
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

// OrderDocuments puts preferred documents first, in first occurrence order.
// Only the supplied paths participate. Unranked documents keep lexical order.
// +spec=Ordering cannot add an entry from outside the eligible set.
// +link=component://docs/engine.md#反向查找调用者
func OrderDocuments(paths, preferred []string) {
	if len(preferred) > 0 {
		rank := make(map[string]int, len(preferred))
		for i, name := range preferred {
			if _, ok := rank[name]; !ok {
				rank[name] = i
			}
		}
		// Partition once so sorting the ordinary suffix needs no map lookups.
		n := 0
		for i, name := range paths {
			if _, ok := rank[name]; ok {
				paths[i], paths[n] = paths[n], paths[i]
				n++
			}
		}
		slices.SortFunc(paths[:n], func(a, b string) int { return cmp.Compare(rank[a], rank[b]) })
		paths = paths[n:]
	}
	slices.Sort(paths)
}

// newExhaustiveQueue takes ownership of unique, in-scope catalog paths. Exhaustive
// requests need no candidate index.
func newExhaustiveQueue(paths, roots []string) *queue {
	OrderDocuments(paths, roots)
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
		q.rank()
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
		if _, known := c.imports[p.Import]; !known {
			c.imports[p.Import] = false
		}
	}
}

// commit advances coverage after a successful publication and returns
// the number of newly published paths.
func (q *queue) commit(missing MissingImports) int {
	n := q.staged
	q.pending = q.pending[n:]
	q.roots = max(0, q.roots-n)
	q.staged = 0
	// Keep just one bit of feedback per pending site. Reverse scans may
	// rerank even a single remaining candidate against newly found paths.
	for _, name := range q.pending[q.roots:] {
		c := q.candidates[name]
		for site := range c.imports {
			c.imports[site] = missing[site]
		}
	}
	q.rank()
	return n
}
