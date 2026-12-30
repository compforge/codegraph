// Package analysis defines the inputs and coverage of a snapshot analysis.
// CodeGraph sessions execute requests and publish immutable graphs.
// +link=component://docs/analysis.md
package analysis

import "github.com/compforge/codegraph/pkg"

// Snapshot lists the material available to one session.
// Paths are slash-separated and relative to the checkout. Components
// supply ownership and language context even before their files are read.
type Snapshot struct {
	ID         string
	Documents  []string
	Components []pkg.Component
}

// Goal selects the evidence needed for a particular query.
type Goal struct {
	incoming bool
	path     string
	offset   int
}

// CalleesAt selects the callable whose declaration name contains the
// zero-based byte offset. Its document is the first root.
func CalleesAt(path string, offset int) *Goal {
	return &Goal{path: path, offset: offset}
}

// CallersAt selects incoming calls to the declaration whose name contains
// the zero-based byte offset. Scope bounds the caller search.
func CallersAt(path string, offset int) *Goal {
	return &Goal{incoming: true, path: path, offset: offset}
}

// Path returns the snapshot-relative document containing the declaration.
func (g Goal) Path() string { return g.path }

// Offset returns the zero-based UTF-8 byte offset within the declaration name.
func (g Goal) Offset() int { return g.offset }

// Incoming selects callers. Otherwise the goal selects callees.
func (g Goal) Incoming() bool { return g.incoming }

// Request selects the starting documents and the depth of analysis.
// Level defaults to the session level. Individual roots are read in first
// occurrence order. AllDocuments uses snapshot-relative path order.
type Request struct {
	Scope Scope
	Roots []Root
	// Goal selects the discovery strategy. Roots may supply extra documents.
	Goal  *Goal
	Level pkg.AnalysisLevel
	// FollowImports expands explicit roots through static imports and
	// language prerequisites within Scope. Automatically discovered documents
	// are ranked after explicit roots. AllDocuments is already exhaustive.
	FollowImports bool
	// InitialBatchSize defaults to one. Later batches double in size.
	InitialBatchSize int
}

// Scope restricts the snapshot by component root and exact document path.
// Within a field entries are alternatives. Both restrictions apply when set.
// A document belongs to its deepest enclosing component.
type Scope struct {
	Components []string
	Documents  []string
}

// Root identifies an analysis starting point. Use DocumentRoot or AllDocuments.
type Root struct {
	path string
	all  bool
}

// DocumentRoot selects exactly one snapshot-relative path.
func DocumentRoot(path string) Root { return Root{path: path} }

// AllDocuments selects every document within the request's search scope.
func AllDocuments() []Root { return []Root{{all: true}} }

// Path returns the selected document, or an empty string for all documents.
func (r Root) Path() string { return r.path }

// IsAll reports whether the root selects the complete search scope.
func (r Root) IsAll() bool { return r.all }
