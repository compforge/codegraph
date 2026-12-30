// Package analysis defines the inputs and coverage of a snapshot analysis.
// CodeGraph sessions execute requests and publish immutable graphs.
// +link=component://docs/analysis.md
package analysis

import (
	"errors"

	"github.com/compforge/codegraph/pkg"
)

// Snapshot lists the material available to one session.
// Paths are slash-separated and relative to the checkout. Components
// supply ownership and language context even before their files are read.
type Snapshot struct {
	ID         string
	Documents  []string
	Components []pkg.Component
}

// Request selects the starting documents and the depth of analysis.
// Level defaults to the session level. Individual roots are read in first
// occurrence order. AllDocuments uses snapshot-relative path order.
type Request struct {
	Scope Scope
	Roots []Root
	// Goal selects the discovery strategy. Roots may supply extra documents.
	Goal  *Goal
	Level Level
	// FollowImports expands explicit roots through static imports and
	// language prerequisites within Scope. Automatically discovered documents
	// are ranked after explicit roots. AllDocuments is already exhaustive.
	FollowImports bool
	// InitialBatchSize defaults to one. Later batches double in size.
	InitialBatchSize int
}

// Validate checks the request independently of a snapshot. A session fills
// in an inherited level before validating, then checks scope and root paths.
// +spec=Call goals select a single discovery strategy and need binding at O1 or O2.
// +link=component://docs/analysis.md#按声明查找直接调用
func (r Request) Validate() error {
	if r.InitialBatchSize < 0 {
		return errors.New("initial batch size must not be negative")
	}
	if r.Level != "" {
		if err := r.Level.Validate(); err != nil {
			return err
		}
	}
	if r.Goal == nil && len(r.Roots) == 0 {
		return errors.New("analysis requires roots")
	}
	if r.Goal != nil {
		if r.Goal.path == "" || r.Goal.offset < 0 {
			return errors.New("call query requires a document path and nonnegative byte offset")
		}
		if r.Level == O0 {
			return errors.New("call query requires O1 or O2")
		}
		if r.FollowImports {
			return errors.New("call query already selects imports, omit FollowImports")
		}
	}
	for _, root := range r.Roots {
		if root.all && (len(r.Roots) > 1 || r.Goal != nil) {
			return errors.New("analysis.AllDocuments cannot be combined with individual roots or a goal")
		}
	}
	return nil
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
