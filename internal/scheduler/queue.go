// Package scheduler selects the next documents for one analysis request.
// It borrows paths and source locations, never source files or a compiler graph.
package scheduler

import (
	"slices"

	"github.com/compforge/codegraph/pkg"
)

// Queue keeps staged documents pending until their batch is published.
// Only candidates after the staged prefix and explicit roots may move.
type Queue struct {
	pending       []string
	roots, staged int
	allowed       func(string) bool
	// A nil entry reserves a root or a path already selected for reading.
	candidates map[string]*candidate
}

// All takes ownership of unique, in-scope catalog paths. Exhaustive
// requests need no candidate index.
func All(paths []string) *Queue {
	slices.Sort(paths)
	return &Queue{pending: paths, roots: len(paths)}
}

// New takes ownership of validated roots, preserving first occurrence
// order. The scope predicate applies to all later proposals.
func New(roots []string, allowed func(string) bool) *Queue {
	q := &Queue{pending: roots[:0], allowed: allowed, candidates: make(map[string]*candidate, len(roots))}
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
func (q *Queue) Len() int { return len(q.pending) }

// Pending returns a snapshot in scheduling order.
func (q *Queue) Pending() []string { return slices.Clone(q.pending) }

// Next reserves a wave within the batch limit, including earlier waves.
// The returned slice is borrowed until the next queue operation.
func (q *Queue) Next(limit int) []string {
	end := min(len(q.pending), limit)
	if q.staged > 0 && end > q.staged {
		// The previous wave exhausted all known work. These candidates
		// have not been through a compiler pass yet.
		q.Rank(nil)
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
func (q *Queue) Propose(p Proposal) {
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

// Commit advances coverage after a successful publication and returns
// the number of newly published paths.
func (q *Queue) Commit(diagnostics []pkg.Diagnostic) int {
	n := q.staged
	q.pending = q.pending[n:]
	q.roots = max(0, q.roots-n)
	q.staged = 0
	q.Rank(diagnostics)
	return n
}
