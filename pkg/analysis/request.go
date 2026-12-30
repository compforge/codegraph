// Package analysis defines the inputs and coverage of a snapshot analysis.
// CodeGraph sessions execute requests and publish immutable graphs.
// +link=component://docs/analysis.md
package analysis

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/compforge/codegraph/pkg"
)

// Snapshot describes one repository revision available to a session.
// Document paths and component roots are relative to the repository root.
// Component ownership and language context are available before any reads.
type Snapshot struct {
	ID         string
	Documents  []string
	Components []pkg.Component
}

// Scope restricts the repository snapshot. Entries within a field are
// alternatives. Nonempty fields intersect. The zero value allows the whole
// snapshot, subject to the session's fixed limits.
type Scope struct {
	// Components selects owners by their exact root. The deepest owner wins.
	Components []string
	// Directories selects physical subtrees, including nested components.
	Directories []string
	// Documents selects exact paths.
	Documents []string
}

// Request selects coverage, starting points and semantic depth independently.
type Request struct {
	Scope Scope
	// Roots are visited in first occurrence order. A call goal requires a
	// symbol first and accepts additional documents as context.
	Roots []Root
	Goal  Goal
	// Level defaults to the session level.
	Level Level
	// InitialBatchSize defaults to one. Later batches double in size.
	InitialBatchSize int
}

// Root identifies a starting document or a declaration within it.
type Root struct {
	path   string
	offset int
	symbol bool
}

// DocumentRoot starts analysis at a snapshot-relative document.
func DocumentRoot(path string) Root { return Root{path: path} }

// SymbolRoot selects a declaration by a zero-based UTF-8 byte offset in its name.
func SymbolRoot(path string, offset int) Root {
	return Root{path: path, offset: offset, symbol: true}
}

func (r Root) Path() string   { return r.path }
func (r Root) IsSymbol() bool { return r.symbol }

// Offset is meaningful only for a symbol root. Zero is a valid offset.
func (r Root) Offset() int { return r.offset }

// Validate checks the request independently of a snapshot. The session
// applies the inherited level and validates scope membership before reading.
// +spec=Only call goals select a symbol. They require binding at O1 or O2.
// +link=component://docs/analysis.md#选择分析目标
func (r Request) Validate() error {
	if r.InitialBatchSize < 0 {
		return errors.New("initial batch size must not be negative")
	}
	if r.Level != "" {
		if err := r.Level.Validate(); err != nil {
			return err
		}
	}
	roots := r.Roots
	switch r.Goal {
	case AllDocuments:
	case RootsOnly, Dependencies:
		if len(roots) == 0 {
			return errors.New("graph analysis requires document roots")
		}
	case Callers, Callees:
		if r.Level == O0 {
			return errors.New("call query requires O1 or O2")
		}
		if len(roots) == 0 || !roots[0].symbol {
			return errors.New("call query requires a symbol as the first root")
		}
		if roots[0].offset < 0 {
			return errors.New("symbol offset must be nonnegative")
		}
	default:
		return fmt.Errorf("unknown analysis goal %d", r.Goal)
	}
	for i, root := range roots {
		if !fs.ValidPath(root.path) || root.path == "." {
			return fmt.Errorf("invalid root document %q", root.path)
		}
		if root.symbol && (i != 0 || r.Goal != Callers && r.Goal != Callees) {
			return fmt.Errorf("unexpected symbol root %q", root.path)
		}
	}
	return nil
}
